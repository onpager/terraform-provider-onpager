package provider

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

type serviceAlertChannelResource struct{ configuredResource }

func NewServiceAlertChannelResource() resource.Resource {
	return &serviceAlertChannelResource{}
}

func (*serviceAlertChannelResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_service_alert_channel"
}

func (*serviceAlertChannelResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	id := idAttribute()
	id.MarkdownDescription = "Stable service binding UUID. Import uses `service_uuid/binding_uuid`."
	resp.Schema = schema.Schema{
		MarkdownDescription: "Bind one service to an existing channel in its team's catalog for alert notifications.",
		Attributes: map[string]schema.Attribute{
			"id":              id,
			"service_id":      routingOwnerAttribute("service"),
			"team_channel_id": uuidAttribute("Channel in the service owner's catalog, such as `onpager_team_channel.example.id`. Changing it updates the binding in place."),
			"revision":        schema.Int64Attribute{Computed: true, MarkdownDescription: "Revision of this binding. Update and destroy use its strong ETag in `If-Match`."},
		},
	}
}

type serviceAlertChannelModel struct {
	ID            types.String `tfsdk:"id"`
	ServiceID     types.String `tfsdk:"service_id"`
	TeamChannelID types.String `tfsdk:"team_channel_id"`
	Revision      types.Int64  `tfsdk:"revision"`
}

func serviceAlertChannelState(service types.String, binding client.ServiceAlertChannel) serviceAlertChannelModel {
	m := serviceAlertChannelModel{
		ID: types.StringValue(binding.ID), ServiceID: service,
		TeamChannelID: types.StringValue(binding.TeamChannelID), Revision: types.Int64Null(),
	}
	// Incomplete success receipts keep the binding UUID and requested channel.
	// Only a verified revision can authorize the next write.
	if binding.Revision > 0 {
		m.Revision = types.Int64Value(binding.Revision)
	}
	return m
}

func (r *serviceAlertChannelResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan serviceAlertChannelModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	key := newRequestID()
	v, err := r.client.CreateServiceAlertChannel(ctx, plan.ServiceID.ValueString(), plan.TeamChannelID.ValueString(), key)
	if validID(v.ID) {
		resp.Diagnostics.Append(resp.State.Set(ctx, serviceAlertChannelState(plan.ServiceID, v))...)
	}
	if err != nil {
		serviceBindingWriteError(&resp.Diagnostics, "create", key, err)
	}
}

func (r *serviceAlertChannelResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var old serviceAlertChannelModel
	resp.Diagnostics.Append(req.State.Get(ctx, &old)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := r.client.GetServiceAlertChannel(ctx, old.ServiceID.ValueString(), old.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "read OnPager service channel binding", err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, serviceAlertChannelState(old.ServiceID, v))...)
}

func (r *serviceAlertChannelResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var old, plan serviceAlertChannelModel
	resp.Diagnostics.Append(req.State.Get(ctx, &old)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if old.Revision.ValueInt64() <= 0 {
		resp.Diagnostics.AddError("Missing OnPager binding revision", "Refresh the service channel binding before updating it.")
		return
	}
	key := newRequestID()
	v, err := r.client.UpdateServiceAlertChannel(ctx, old.ServiceID.ValueString(), old.ID.ValueString(), plan.TeamChannelID.ValueString(), old.Revision.ValueInt64(), key)
	if validID(v.ID) {
		resp.Diagnostics.Append(resp.State.Set(ctx, serviceAlertChannelState(old.ServiceID, v))...)
	}
	if err != nil {
		serviceBindingWriteError(&resp.Diagnostics, "update", key, err)
	}
}

func serviceBindingWriteError(d *diag.Diagnostics, action, key string, err error) {
	var api *client.APIError
	if errors.As(err, &api) && api.StatusCode < 500 {
		apiDiagnostic(d, action+" OnPager service channel binding", err)
		return
	}
	d.AddError("Unable to confirm OnPager service channel binding "+action, fmt.Sprintf(
		"%s. To recover the receipt within 24 hours, use the same principal, method, path, body and original If-Match if present, with Idempotency-Key %s. Verify the binding before applying again. If it exists outside state, import service_uuid/binding_uuid.", err, key))
}

func (r *serviceAlertChannelResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var old serviceAlertChannelModel
	resp.Diagnostics.Append(req.State.Get(ctx, &old)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteServiceAlertChannel(ctx, old.ServiceID.ValueString(), old.ID.ValueString(), old.Revision.ValueInt64()); err != nil {
		apiDiagnostic(&resp.Diagnostics, "delete OnPager service channel binding", err)
	}
}

func (*serviceAlertChannelResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	routingScopedImport(ctx, req, resp, "service_id")
}
