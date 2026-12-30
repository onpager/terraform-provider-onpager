package provider

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

type handoverResource struct{ configuredResource }
type handoverModel struct {
	ID         types.String `tfsdk:"id"`
	TeamID     types.String `tfsdk:"team_id"`
	ScheduleID types.String `tfsdk:"schedule_id"`
	Enabled    types.Bool   `tfsdk:"enabled"`
	Channels   types.Set    `tfsdk:"oncall_channel_ids"`
	Revision   types.Int64  `tfsdk:"revision"`
}

func NewScheduleHandoverResource() resource.Resource { return &handoverResource{} }
func (*handoverResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_schedule_handover"
}
func (*handoverResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := scheduleSectionAttributes()
	attrs["enabled"] = schema.BoolAttribute{Required: true, MarkdownDescription: "Broadcast future on-call changes. Enabling requires at least one selected team channel. Disabling preserves the configured selection. Destroy clears the selection even for an inactive team or disabled schedule."}
	attrs["revision"] = schema.Int64Attribute{Computed: true, MarkdownDescription: "Independent handover settings revision sent in the PUT body. An unwritten section has revision 0. A stale write returns HTTP 409 and requires a fresh plan."}
	resp.Schema = schema.Schema{MarkdownDescription: "Manage handover notifications to selected team channels when a schedule's on-call roster changes.", Attributes: attrs}
}

func scheduleSectionAttributes() map[string]schema.Attribute {
	team := uuidAttribute("Owning team UUID. Changing it replaces the resource.")
	schedule := uuidAttribute("Schedule UUID belonging to this team. Changing it replaces the resource.")
	team.PlanModifiers = []planmodifier.String{stringplanmodifier.RequiresReplace()}
	schedule.PlanModifiers = []planmodifier.String{stringplanmodifier.RequiresReplace()}
	return map[string]schema.Attribute{
		"id":          schema.StringAttribute{Computed: true, MarkdownDescription: "Stable scoped identity `team_id/schedule_id`, also used for import.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		"team_id":     team,
		"schedule_id": schedule,
		"oncall_channel_ids": schema.SetAttribute{
			Required: true, ElementType: types.StringType, Validators: []validator.Set{scheduleSelectionRule{}},
			MarkdownDescription: "Complete set of up to 100 distinct nonzero canonical lowercase team channel UUIDs. Select `onpager_team_channel` entries belonging to this team with `oncall = true`. Required without a default. Null is invalid. An explicit `[]` clears the selection. Disabled selections still block channel removal and address changes.",
		},
	}
}

type scheduleSelectionRule struct{}

func (scheduleSelectionRule) Description(context.Context) string {
	return "Select up to 100 distinct nonzero canonical lowercase UUIDs."
}
func (v scheduleSelectionRule) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (v scheduleSelectionRule) ValidateSet(ctx context.Context, req validator.SetRequest, resp *validator.SetResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if len(req.ConfigValue.Elements()) > 100 {
		resp.Diagnostics.AddAttributeError(req.Path, "Too many selections", v.Description(ctx))
		return
	}
	for _, value := range req.ConfigValue.Elements() {
		s, ok := value.(types.String)
		if !ok || s.IsNull() || !s.IsUnknown() && !validID(s.ValueString()) {
			resp.Diagnostics.AddAttributeError(req.Path, "Invalid selection", v.Description(ctx))
			return
		}
	}
}
func handoverID(v handoverModel) string {
	return v.TeamID.ValueString() + "/" + v.ScheduleID.ValueString()
}
func handoverIdentity(v handoverModel) diag.Diagnostics {
	return scheduleSectionIdentity(v.ID, v.TeamID, v.ScheduleID)
}

func scheduleSectionIdentity(id, team, schedule types.String) diag.Diagnostics {
	var d diag.Diagnostics
	if !validID(team.ValueString()) || !validID(schedule.ValueString()) || !id.IsNull() && !id.IsUnknown() && id.ValueString() != team.ValueString()+"/"+schedule.ValueString() {
		d.AddError("Invalid schedule settings identity", "Use known canonical lowercase team and schedule UUIDs matching the saved team_id/schedule_id identity.")
	}
	return d
}
func handoverInput(v handoverModel) (client.ScheduleHandover, diag.Diagnostics) {
	d := handoverIdentity(v)
	out := client.ScheduleHandover{Enabled: v.Enabled.ValueBool(), OncallChannelIDs: []string{}}
	if v.Enabled.IsUnknown() || v.Enabled.IsNull() || v.Channels.IsUnknown() || v.Channels.IsNull() {
		d.AddError("Unknown handover settings", "enabled and oncall_channel_ids must be known and non-null before saving.")
		return out, d
	}
	if len(v.Channels.Elements()) > 100 {
		d.AddError("Too many handover channels", "Select at most 100 team channel UUIDs.")
		return out, d
	}
	for _, value := range v.Channels.Elements() {
		s, ok := value.(types.String)
		if !ok || s.IsUnknown() || s.IsNull() || !validID(s.ValueString()) {
			d.AddError("Invalid handover channel", "Every selected channel must be a known nonzero canonical lowercase team channel UUID.")
			return out, d
		}
		out.OncallChannelIDs = append(out.OncallChannelIDs, s.ValueString())
	}
	if out.Enabled && len(out.OncallChannelIDs) == 0 {
		d.AddError("Missing handover channels", "enabled=true requires at least one explicit team channel UUID in oncall_channel_ids.")
	}
	return out, d
}
func (*handoverResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var v handoverModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &v)...)
	if resp.Diagnostics.HasError() || v.Enabled.IsUnknown() || v.Enabled.IsNull() || v.Channels.IsUnknown() || v.Channels.IsNull() {
		return
	}
	if v.Enabled.ValueBool() && len(v.Channels.Elements()) == 0 {
		resp.Diagnostics.AddAttributeError(path.Root("oncall_channel_ids"), "Missing handover channels", "enabled=true requires at least one explicit on-call team channel UUID.")
	}
}
func handoverSave(ctx context.Context, state *tfsdk.State, p handoverModel, v client.ScheduleHandover, partial bool) diag.Diagnostics {
	var d diag.Diagnostics
	p.ID = types.StringValue(handoverID(p))
	p.Revision = types.Int64Null()
	if v.Revision > 0 {
		p.Revision = types.Int64Value(v.Revision)
	}
	if !partial {
		p.Enabled = types.BoolValue(v.Enabled)
		p.Channels, d = types.SetValueFrom(ctx, types.StringType, v.OncallChannelIDs)
	}
	d.Append(state.Set(ctx, p)...)
	return d
}
func (r *handoverResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var p handoverModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &p)...)
	input, d := handoverInput(p)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Only the exact handover slot provides the expected independent revision.
	before, err := r.client.GetScheduleHandover(ctx, p.TeamID.ValueString(), p.ScheduleID.ValueString())
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "read current OnPager handover settings", err)
		return
	}
	if len(before.OncallChannelIDs) > 0 {
		resp.Diagnostics.AddError("Handover settings require import", "This schedule already has selected team channels. Import team_id/schedule_id before applying, even when handover is disabled.")
		return
	}
	input.Revision = before.Revision
	v, err := r.client.PutScheduleHandover(ctx, p.TeamID.ValueString(), p.ScheduleID.ValueString(), input)
	if err != nil {
		if v.Committed {
			resp.Diagnostics.Append(handoverSave(ctx, &resp.State, p, v, true)...)
		}
		apiDiagnostic(&resp.Diagnostics, "save OnPager handover settings", err)
		return
	}
	resp.Diagnostics.Append(handoverSave(ctx, &resp.State, p, v, false)...)
}
func (r *handoverResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var p handoverModel
	resp.Diagnostics.Append(req.State.Get(ctx, &p)...)
	resp.Diagnostics.Append(handoverIdentity(p)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := r.client.GetScheduleHandover(ctx, p.TeamID.ValueString(), p.ScheduleID.ValueString())
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "read OnPager handover settings", err)
		return
	}
	if v.Revision == 0 {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(handoverSave(ctx, &resp.State, p, v, false)...)
}
func (r *handoverResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var p, old handoverModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &p)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &old)...)
	input, d := handoverInput(p)
	resp.Diagnostics.Append(d...)
	resp.Diagnostics.Append(handoverIdentity(old)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if handoverID(p) != handoverID(old) {
		resp.Diagnostics.AddError("Handover slot changed", "Changing team_id or schedule_id requires replacement.")
		return
	}
	if old.Revision.IsNull() || old.Revision.IsUnknown() || old.Revision.ValueInt64() < 1 {
		resp.Diagnostics.AddError("Missing handover revision", "Refresh the exact handover slot before updating its settings.")
		return
	}
	input.Revision = old.Revision.ValueInt64()
	v, err := r.client.PutScheduleHandover(ctx, p.TeamID.ValueString(), p.ScheduleID.ValueString(), input)
	if err != nil {
		if v.Committed {
			resp.Diagnostics.Append(handoverSave(ctx, &resp.State, p, v, true)...)
		}
		apiDiagnostic(&resp.Diagnostics, "update OnPager handover settings", err)
		return
	}
	resp.Diagnostics.Append(handoverSave(ctx, &resp.State, p, v, false)...)
}
func (r *handoverResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var p handoverModel
	resp.Diagnostics.Append(req.State.Get(ctx, &p)...)
	resp.Diagnostics.Append(handoverIdentity(p)...)
	if resp.Diagnostics.HasError() {
		return
	}
	before, err := r.client.GetScheduleHandover(ctx, p.TeamID.ValueString(), p.ScheduleID.ValueString())
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "read OnPager handover settings before disable", err)
		return
	}
	if before.Revision == 0 {
		return
	}
	if p.Revision.IsNull() || p.Revision.IsUnknown() || p.Revision.ValueInt64() < 1 {
		resp.Diagnostics.AddError("Missing handover revision", "Refresh the exact handover slot before disabling its settings.")
		return
	}
	_, err = r.client.PutScheduleHandover(ctx, p.TeamID.ValueString(), p.ScheduleID.ValueString(), client.ScheduleHandover{Enabled: false, OncallChannelIDs: []string{}, Revision: p.Revision.ValueInt64()})
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "disable OnPager handover settings", err)
	}
}
func (*handoverResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	if len(parts) != 2 || !validID(parts[0]) || !validID(parts[1]) {
		resp.Diagnostics.AddError("Invalid handover import ID", "Use team_id/schedule_id with nonzero canonical lowercase UUIDs.")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, handoverModel{ID: types.StringValue(req.ID), TeamID: types.StringValue(parts[0]), ScheduleID: types.StringValue(parts[1]), Enabled: types.BoolNull(), Channels: types.SetNull(types.StringType), Revision: types.Int64Null()})...)
}
