package provider

import (
	"context"
	"errors"
	"math"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

type correlationRuleResource struct{ configuredResource }

type correlationRuleModel struct {
	ID                 types.String `tfsdk:"id"`
	Revision           types.Int64  `tfsdk:"revision"`
	Name               types.String `tfsdk:"name"`
	TeamID             types.String `tfsdk:"team_id"`
	AllIntegrations    types.Bool   `tfsdk:"all_integrations"`
	IntegrationIDs     types.List   `tfsdk:"integration_ids"`
	Expression         types.String `tfsdk:"expression"`
	Fields             types.List   `tfsdk:"fields"`
	IncludeService     types.Bool   `tfsdk:"include_service"`
	WindowMinutes      types.Int64  `tfsdk:"window_minutes"`
	Enabled            types.Bool   `tfsdk:"enabled"`
	GroupingEnabled    types.Bool   `tfsdk:"grouping_enabled"`
	GroupingMaxMinutes types.Int64  `tfsdk:"grouping_max_minutes"`
	GroupingPriority   types.Int64  `tfsdk:"grouping_priority"`
}

func NewCorrelationRuleResource() resource.Resource { return &correlationRuleResource{} }
func (*correlationRuleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_correlation_rule"
}
func (*correlationRuleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	empty := listdefault.StaticValue(types.ListValueMust(types.StringType, nil))
	resp.Schema = schema.Schema{MarkdownDescription: "Manage one alert correlation rule for the tenant or an active team, including optional alert grouping before escalation.", Attributes: map[string]schema.Attribute{
		"id":                   idAttribute(),
		"revision":             schema.Int64Attribute{Computed: true, MarkdownDescription: "Positive rule revision. Updates and deletion send this revision as a strong numeric `If-Match`. An unchanged replacement retains the revision."},
		"name":                 schema.StringAttribute{Required: true, MarkdownDescription: "Nonblank rule name of up to 200 Unicode characters without NUL. The name need not be unique."},
		"team_id":              optionalUUID("Active team UUID. Omit or set to null for tenant scope. Changing the scope updates the existing rule."),
		"all_integrations":     schema.BoolAttribute{Required: true, MarkdownDescription: "Set to `true` for all current and future integrations, or `false` to select specific integrations with `integration_ids`."},
		"integration_ids":      schema.ListAttribute{Optional: true, Computed: true, ElementType: types.StringType, Default: empty, MarkdownDescription: "List of 1–100 distinct nonzero canonical lowercase integration UUIDs when `all_integrations` is false. Use an empty list when true. Omission or null defaults to an empty list. Terraform preserves list order."},
		"expression":           schema.StringAttribute{Required: true, MarkdownDescription: "Nonblank CEL condition over alert branches. Control checks the expression. Use at most 4096 UTF-8 bytes without NUL. The expression is stored in Terraform state."},
		"fields":               schema.ListAttribute{Optional: true, Computed: true, ElementType: types.StringType, Default: empty, MarkdownDescription: "Ordered list of up to 16 distinct, nonblank literal label names. Each name may contain up to 256 UTF-8 bytes without NUL. Dots, slashes and whitespace are preserved. Omission or null defaults to an empty list, allowed only with `include_service = true`."},
		"include_service":      schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false), MarkdownDescription: "Include the assigned catalog service in the correlation key. Requires `team_id` when true. Defaults to false on omission or null."},
		"window_minutes":       schema.Int64Attribute{Required: true, Validators: []validator.Int64{integerRange{1, 1440}}, MarkdownDescription: "Fixed diagnostic window and initial group admission window, in whole minutes from 1 to 1440."},
		"enabled":              schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(true), MarkdownDescription: "Enable the rule. Omission or null defaults to true. A disabled rule remains readable and counts toward the tenant limit."},
		"grouping_enabled":     schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false), MarkdownDescription: "Allow this rule to group alerts before escalation when the rule is enabled. Omission or null defaults to false."},
		"grouping_max_minutes": schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(0), Validators: []validator.Int64{integerRange{0, 1440}}, MarkdownDescription: "Maximum admission time from group opening. Omission, null or zero uses a fixed window. A positive value requires `grouping_enabled = true` and must be at least `window_minutes` and at most 1440."},
		"grouping_priority":    schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(0), Validators: []validator.Int64{integerRange{0, math.MaxInt32}}, MarkdownDescription: "Grouping priority from 0 to 2147483647. Lower values take precedence within a scope. Omission or null defaults to 0."},
	}}
}

// A team or integration may refer to another resource in the same plan.
// Check known relationships even while the referenced UUID is unresolved.
func (m correlationRuleModel) validatePartial(d *diag.Diagnostics) {
	if m.IncludeService.ValueBool() && m.TeamID.IsNull() {
		d.AddAttributeError(path.Root("include_service"), "Missing team", "Set team_id to use include_service.")
	}
	if !m.Fields.IsUnknown() && !m.IncludeService.IsUnknown() && len(m.Fields.Elements()) == 0 && !m.IncludeService.ValueBool() {
		d.AddAttributeError(path.Root("fields"), "Missing correlation key", "Specify at least one field or enable include_service on a team rule.")
	}
	if !m.AllIntegrations.IsUnknown() && !m.IntegrationIDs.IsUnknown() && m.AllIntegrations.ValueBool() != (len(m.IntegrationIDs.Elements()) == 0) {
		d.AddAttributeError(path.Root("integration_ids"), "Invalid source selection", "Supply integration_ids only when all_integrations is false. Select at least one integration in that case.")
	}
	limit := m.GroupingMaxMinutes.ValueInt64()
	if limit > 0 && (!m.GroupingEnabled.IsUnknown() && !m.GroupingEnabled.ValueBool() || limit < m.WindowMinutes.ValueInt64()) {
		d.AddAttributeError(path.Root("grouping_max_minutes"), "Invalid grouping window", "A positive grouping_max_minutes requires grouping_enabled = true and must be at least window_minutes.")
	}
}

func (m correlationRuleModel) input(ctx context.Context, planning bool) (client.CorrelationRuleInput, diag.Diagnostics) {
	var d diag.Diagnostics
	var in client.CorrelationRuleInput
	// Configuration may contain unresolved references. A full replacement
	// must never turn such a reference into a default or a scope change.
	values := []attr.Value{m.Name, m.AllIntegrations, m.IntegrationIDs, m.Expression, m.Fields, m.IncludeService, m.WindowMinutes, m.Enabled, m.GroupingEnabled, m.GroupingMaxMinutes, m.GroupingPriority}
	values = append(values, m.IntegrationIDs.Elements()...)
	values = append(values, m.Fields.Elements()...)
	if !m.TeamID.IsNull() {
		values = append(values, m.TeamID)
	}
	for _, v := range values {
		if v.IsUnknown() || !planning && v.IsNull() {
			if planning {
				m.validatePartial(&d)
			} else {
				d.AddError("Incomplete correlation rule", "Resolve all rule settings and list elements before applying the configuration. Only team_id may remain null.")
			}
			return in, d
		}
	}
	in = client.CorrelationRuleInput{
		Name: m.Name.ValueString(), TeamID: m.TeamID.ValueStringPointer(), AllIntegrations: m.AllIntegrations.ValueBool(), IntegrationIDs: []string{},
		Expression: m.Expression.ValueString(), Fields: []string{}, IncludeService: m.IncludeService.ValueBool(),
		WindowMinutes: m.WindowMinutes.ValueInt64(), Enabled: m.Enabled.ValueBool(),
		GroupingEnabled: m.GroupingEnabled.ValueBool(), GroupingMaxMinutes: m.GroupingMaxMinutes.ValueInt64(), GroupingPriority: m.GroupingPriority.ValueInt64(),
	}
	if !m.IntegrationIDs.IsNull() {
		d.Append(m.IntegrationIDs.ElementsAs(ctx, &in.IntegrationIDs, false)...)
	}
	if !m.Fields.IsNull() {
		d.Append(m.Fields.ElementsAs(ctx, &in.Fields, false)...)
	}
	if !d.HasError() {
		if err := in.Validate(); err != nil {
			d.AddError("Invalid correlation rule", err.Error())
		}
	}
	return in, d
}

func (*correlationRuleResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m correlationRuleModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if !resp.Diagnostics.HasError() {
		_, d := m.input(ctx, true)
		resp.Diagnostics.Append(d...)
	}
}

func (r *correlationRuleResource) save(ctx context.Context, plan tfsdk.Plan, prior *correlationRuleModel, state *tfsdk.State, d *diag.Diagnostics) {
	var m correlationRuleModel
	d.Append(plan.Get(ctx, &m)...)
	if d.HasError() {
		return
	}
	in, diags := m.input(ctx, false)
	d.Append(diags...)
	if d.HasError() {
		return
	}
	var v client.CorrelationRule
	var err error
	if prior == nil {
		v, err = r.client.CreateCorrelationRule(ctx, in)
		var apiErr *client.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == 409 {
			d.AddError("Unable to create OnPager correlation rule", "Control returned HTTP 409. Check the tenant limit of 50 rules, including disabled rules.")
			return
		}
		m.ID = types.StringValue(v.ID)
	} else {
		if !m.ID.IsNull() && !m.ID.IsUnknown() && !m.ID.Equal(prior.ID) {
			d.AddError("Invalid correlation rule identity", "An update must use the existing rule UUID.")
			return
		}
		m.ID = prior.ID
		v, err = r.client.UpdateCorrelationRule(ctx, prior.ID.ValueString(), prior.Revision.ValueInt64(), in)
	}
	// Successful writes echo the complete input. The client verifies equality
	// and preserves trustworthy receipt fields even if validation fails.
	if v.Committed && validID(m.ID.ValueString()) {
		m.Revision = types.Int64Null()
		if v.Revision > 0 {
			m.Revision = types.Int64Value(v.Revision)
		}
		d.Append(state.Set(ctx, m)...)
	}
	if err != nil {
		apiDiagnostic(d, "save OnPager correlation rule", err)
	}
}

func (r *correlationRuleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.save(ctx, req.Plan, nil, &resp.State, &resp.Diagnostics)
}

func (r *correlationRuleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var prior correlationRuleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if !resp.Diagnostics.HasError() {
		r.save(ctx, req.Plan, &prior, &resp.State, &resp.Diagnostics)
	}
}

func (r *correlationRuleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var prior correlationRuleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := r.client.GetCorrelationRule(ctx, prior.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "read OnPager correlation rule", err)
		return
	}
	m := correlationRuleModel{
		ID: types.StringValue(v.ID), Revision: types.Int64Value(v.Revision),
		Name: types.StringValue(v.Name), TeamID: types.StringPointerValue(v.TeamID), AllIntegrations: types.BoolValue(v.AllIntegrations),
		Expression: types.StringValue(v.Expression), IncludeService: types.BoolValue(v.IncludeService),
		WindowMinutes: types.Int64Value(v.WindowMinutes), Enabled: types.BoolValue(v.Enabled),
		GroupingEnabled: types.BoolValue(v.GroupingEnabled), GroupingMaxMinutes: types.Int64Value(v.GroupingMaxMinutes), GroupingPriority: types.Int64Value(v.GroupingPriority),
	}
	var d diag.Diagnostics
	m.IntegrationIDs, d = types.ListValueFrom(ctx, types.StringType, v.IntegrationIDs)
	resp.Diagnostics.Append(d...)
	m.Fields, d = types.ListValueFrom(ctx, types.StringType, v.Fields)
	resp.Diagnostics.Append(d...)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

func (r *correlationRuleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var prior correlationRuleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteCorrelationRule(ctx, prior.ID.ValueString(), prior.Revision.ValueInt64()); err != nil {
		apiDiagnostic(&resp.Diagnostics, "delete OnPager correlation rule", err)
	}
}

func (*correlationRuleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importEntity(ctx, req, resp)
}
