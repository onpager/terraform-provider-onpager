package provider

import (
	"context"
	"reflect"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

type workCalendarResource struct{ configuredResource }

func NewWorkCalendarResource() resource.Resource { return &workCalendarResource{} }
func (*workCalendarResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_work_calendar"
}
func workCalendarNameAttribute(description string) schema.StringAttribute {
	v := nameAttribute()
	v.MarkdownDescription = description + " Use 1 through 200 characters without NUL or surrounding whitespace."
	return v
}
func workCalendarScope(description string) schema.StringAttribute {
	v := uuidAttribute(description + " Changing it replaces this resource.")
	v.PlanModifiers = []planmodifier.String{stringplanmodifier.RequiresReplace()}
	return v
}
func workCalendarScheduleAttribute(days string) schema.MapAttribute {
	return schema.MapAttribute{Required: true, ElementType: workCalendarDayType, MarkdownDescription: "Complete local schedule for " + days + ". Provide each key with an ordered list of up to 16 objects containing `start` and `end` in `HH:MM` format. Only an end may equal `24:00`. Use `[]` for a closed day. Intervals must be increasing, with no overlap or touching boundaries."}
}
func (*workCalendarResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{MarkdownDescription: "Manage a team's local work calendar independently of its entries.", Attributes: map[string]schema.Attribute{
		"id":                          idAttribute(),
		"team_id":                     workCalendarScope("Owning team UUID."),
		"name":                        workCalendarNameAttribute("Name unique case-insensitively within this team among non-retired calendars."),
		"calendar_zone":               schema.StringAttribute{Required: true, MarkdownDescription: "IANA time zone for weekly working hours and calendar dates, for example `Europe/Berlin`. Changing it reinterprets local rules, including existing exceptions. The provider request timezone has no effect on these rules."},
		"shorten_minutes":             schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(0), MarkdownDescription: "Minutes to remove on shortened production calendar days. Allowed values are `0`, `60` and `120`. Defaults to `0`."},
		"revision":                    schema.Int64Attribute{Computed: true, MarkdownDescription: "Settings revision used for the strong numeric `If-Match` on replacement and archival. Stale writes return a conflict."},
		"aggregate_revision":          schema.Int64Attribute{Computed: true, MarkdownDescription: "Observed aggregate revision including entries. Writes use each resource's own revision."},
		"base_schedule":               workCalendarScheduleAttribute("all seven weekday keys `MO`, `TU`, `WE`, `TH`, `FR`, `SA`, `SU`"),
		"working_weekend_schedule":    workCalendarScheduleAttribute("the two working weekend keys `SA` and `SU`"),
		"inherit_production_calendar": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false), MarkdownDescription: "Whether to inherit production calendar dates for `production_country_code`. Defaults to `false`."},
		"production_country_code":     schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("RU"), MarkdownDescription: "Existing country code matching `^[A-Z][A-Z0-9_-]{1,15}$`. Defaults to `RU`. Must exist even when inheritance is disabled."},
	}}
}

func (r *workCalendarResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan workCalendarModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in, err := workCalendarInput(ctx, plan)
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "configure OnPager work calendar", err)
		return
	}
	v, err := r.client.CreateWorkCalendar(ctx, plan.TeamID.ValueString(), in)
	if validID(v.ID) && v.TeamID == plan.TeamID.ValueString() {
		plan.ID = types.StringValue(v.ID)
		plan.Revision = workCalendarNullableInt(v.Revision)
		plan.AggregateRevision = workCalendarNullableInt(v.AggregateRevision)
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	}
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "create OnPager work calendar", err)
		return
	}
	if !reflect.DeepEqual(in, v.WorkCalendarInput) {
		resp.Diagnostics.AddError("Unconfirmed calendar settings", "OnPager returned a different configuration after the write. Refresh and review the local schedule before retrying.")
	}
}
func (r *workCalendarResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state workCalendarModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := r.client.GetWorkCalendar(ctx, state.TeamID.ValueString(), state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "read OnPager work calendar", err)
		return
	}
	if v.Retired {
		resp.State.RemoveResource(ctx)
		return
	}
	next, err := workCalendarState(ctx, v)
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "read OnPager weekly settings", err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, next)...)
}
func (r *workCalendarResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state workCalendarModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in, err := workCalendarInput(ctx, plan)
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "configure OnPager work calendar", err)
		return
	}
	v, err := r.client.UpdateWorkCalendar(ctx, state.TeamID.ValueString(), state.ID.ValueString(), state.Revision.ValueInt64(), in)
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "update OnPager work calendar", err)
		return
	}
	plan.ID = state.ID
	plan.Revision = types.Int64Value(v.Revision)
	plan.AggregateRevision = types.Int64Value(v.AggregateRevision)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	if !reflect.DeepEqual(in, v.WorkCalendarInput) {
		resp.Diagnostics.AddError("Unconfirmed calendar settings", "OnPager returned a different configuration after the write. Refresh and review the local schedule before retrying.")
	}
}
func (r *workCalendarResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state workCalendarModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.ArchiveWorkCalendar(ctx, state.TeamID.ValueString(), state.ID.ValueString(), state.Revision.ValueInt64()); err != nil {
		apiDiagnostic(&resp.Diagnostics, "archive OnPager work calendar", err)
	}
}
func (*workCalendarResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	if len(parts) != 2 || !validID(parts[0]) || !validID(parts[1]) {
		resp.Diagnostics.AddError("Invalid work calendar import ID", "Use team_uuid/calendar_uuid.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("team_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
}

func (*workCalendarResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var country types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("production_country_code"), &country)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := workCalendarCountryCodeError(country); err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("production_country_code"), "Invalid production country code", err.Error())
		return
	}

	if !req.Config.Raw.IsFullyKnown() {
		return
	}
	var config workCalendarModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if _, err := workCalendarInput(ctx, config); err != nil {
		apiDiagnostic(&resp.Diagnostics, "configure OnPager work calendar", err)
	}
}
