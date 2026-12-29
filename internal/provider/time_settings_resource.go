package provider

import (
	"context"
	"errors"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

type timeSettingsResource struct{ configuredResource }

type timeSettingsModel struct {
	ID              types.String `tfsdk:"id"`
	DefaultTimeZone types.String `tfsdk:"default_time_zone"`
	Revision        types.Int64  `tfsdk:"revision"`
}

func NewTimeSettingsResource() resource.Resource { return &timeSettingsResource{} }

func (*timeSettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_time_settings"
}

func (*timeSettingsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manage the tenant's explicit default time zone for shared notifications and users who inherit the tenant setting. Destroy resets the tenant default to `UTC`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Singleton ID and import key `tenant`. Configure one resource per tenant.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"default_time_zone": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "IANA time zone name of 1–255 bytes, such as `Europe/Berlin` or `UTC`. Empty strings, null, `Local` and numeric offsets are invalid. An explicit `UTC` is a managed setting. Changes apply in place.",
			},
			"revision": schema.Int64Attribute{
				Computed:            true,
				MarkdownDescription: "Positive tenant time settings revision. The provider verifies the strong numeric ETag and uses the saved revision for conditional update and destroy.",
			},
		},
	}
}

func (*timeSettingsResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var zone types.String
	field := path.Root("default_time_zone")
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, field, &zone)...)
	if !resp.Diagnostics.HasError() && !zone.IsUnknown() && client.ValidateTimezone(zone.ValueString()) != nil {
		resp.Diagnostics.AddAttributeError(field, "Invalid tenant time zone", "Use one IANA time zone name, such as Europe/Berlin or UTC.")
	}
}

func (r *timeSettingsResource) read(ctx context.Context, importing bool, state *tfsdk.State, d *diag.Diagnostics) {
	v, err := r.client.GetTimeSettings(ctx)
	if err != nil {
		apiDiagnostic(d, "read tenant time settings", err)
		return
	}
	if !v.Configured {
		if importing {
			d.AddError("No explicit tenant time zone", "The tenant inherits UTC. Apply the resource without an import block to create an explicit setting.")
		} else {
			state.RemoveResource(ctx)
		}
		return
	}
	d.Append(state.Set(ctx, timeSettingsModel{
		ID:              types.StringValue("tenant"),
		DefaultTimeZone: types.StringValue(v.DefaultTimeZone),
		Revision:        types.Int64Value(v.Revision),
	})...)
}

func (r *timeSettingsResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	r.read(ctx, false, &resp.State, &resp.Diagnostics)
}

func (r *timeSettingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID != "tenant" {
		resp.Diagnostics.AddError("Invalid time settings import ID", "Use the literal ID `tenant`.")
		return
	}
	r.read(ctx, true, &resp.State, &resp.Diagnostics)
}

func timeSettingsRevision(ctx context.Context, state tfsdk.State, d *diag.Diagnostics) int64 {
	var m timeSettingsModel
	d.Append(state.Get(ctx, &m)...)
	if !d.HasError() && (m.ID.ValueString() != "tenant" || m.Revision.ValueInt64() <= 0) {
		d.AddError("Missing tenant time settings revision", "Refresh the tenant time settings to obtain their current revision before making changes.")
	}
	return m.Revision.ValueInt64()
}

func (r *timeSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan timeSettingsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := r.client.CreateTimeSettings(ctx, plan.DefaultTimeZone.ValueString())
	var api *client.APIError
	if errors.As(err, &api) && api.StatusCode == http.StatusConflict {
		resp.Diagnostics.AddError("Tenant time settings already exist", "Control returned HTTP 409. Import the explicit setting using the literal ID `tenant`, even if the configured time zone matches.")
		return
	}
	plan.saveReceipt(ctx, v, &resp.State, &resp.Diagnostics)
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "create tenant time settings", err)
	}
}

func (r *timeSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan timeSettingsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	revision := timeSettingsRevision(ctx, req.State, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := r.client.ReplaceTimeSettings(ctx, revision, plan.DefaultTimeZone.ValueString())
	plan.saveReceipt(ctx, v, &resp.State, &resp.Diagnostics)
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "replace tenant time settings", err)
	}
}

func (m timeSettingsModel) saveReceipt(ctx context.Context, v client.TimeSettingsReceipt, state *tfsdk.State, d *diag.Diagnostics) {
	if !v.Committed {
		return
	}
	// Control saves the exact zone. A malformed receipt preserves that intent
	// but must invalidate the old precondition until a successful refresh.
	m.ID = types.StringValue("tenant")
	m.Revision = types.Int64Null()
	if v.Revision > 0 {
		m.Revision = types.Int64Value(v.Revision)
	}
	d.Append(state.Set(ctx, m)...)
}

func (r *timeSettingsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	revision := timeSettingsRevision(ctx, req.State, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteTimeSettings(ctx, revision); err != nil {
		apiDiagnostic(&resp.Diagnostics, "reset tenant time settings", err)
	}
}
