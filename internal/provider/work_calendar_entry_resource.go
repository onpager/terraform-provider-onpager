package provider

import (
	"context"
	"errors"
	"reflect"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

type workCalendarEntryResource struct{ configuredResource }

func NewWorkCalendarEntryResource() resource.Resource { return &workCalendarEntryResource{} }
func (*workCalendarEntryResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_work_calendar_entry"
}
func (*workCalendarEntryResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{MarkdownDescription: "Manage one local calendar exception by UUID and its own revision.", Attributes: map[string]schema.Attribute{
		"id":            idAttribute(),
		"team_id":       workCalendarScope("Owning team UUID."),
		"calendar_id":   workCalendarScope("Owning calendar UUID."),
		"calendar_zone": schema.StringAttribute{Required: true, MarkdownDescription: "Expected IANA zone of the parent calendar. Reference its `calendar_zone` directly. All creates and updates check this zone, including absolute intervals. A mismatch returns `409 calendar_zone_mismatch`."},
		"revision":      schema.Int64Attribute{Computed: true, MarkdownDescription: "Entry revision used for the strong numeric `If-Match` on replacement and deletion, independent of parent settings and sibling entries."},
		"name":          workCalendarNameAttribute("Exception name."),
		"effect":        schema.StringAttribute{Required: true, MarkdownDescription: "Apply `working` or `non_working` time.", Validators: []validator.String{enumRule{"working", "non_working"}}},
		"rule_type":     schema.StringAttribute{Required: true, MarkdownDescription: "Choose `date` for one calendar day, `date_range` for inclusive dates, `datetime_interval` for absolute instants, `weekly` for a weekday set or `yearly` for a month and day. Omit inapplicable fields.", Validators: []validator.String{enumRule{"date", "date_range", "datetime_interval", "weekly", "yearly"}}},
		"start_date":    schema.StringAttribute{Optional: true, MarkdownDescription: "Inclusive date in `calendar_zone` as `YYYY-MM-DD`. Required for `date` and `date_range`. Optional lower bound for `weekly` and `yearly`."},
		"end_date":      schema.StringAttribute{Optional: true, MarkdownDescription: "Inclusive date in `calendar_zone` as `YYYY-MM-DD`. Required for `date_range`. Optional upper bound for `weekly` and `yearly`. Cannot precede `start_date`."},
		"starts_at":     schema.StringAttribute{Optional: true, MarkdownDescription: "Inclusive start for `datetime_interval` only. Requires RFC3339 with `Z` or an explicit offset and at most six fractional digits. Calendars linked to schedules require whole seconds. Equivalent instants preserve the configured spelling."},
		"ends_at":       schema.StringAttribute{Optional: true, MarkdownDescription: "Exclusive end for `datetime_interval` only. Must follow `starts_at` and use the same RFC3339 precision and explicit offset rules."},
		"weekdays":      schema.SetAttribute{Optional: true, ElementType: types.StringType, MarkdownDescription: "One to seven calendar-local weekday codes from `MO`, `TU`, `WE`, `TH`, `FR`, `SA`, `SU`. Required only for `weekly`."},
		"month":         schema.Int64Attribute{Optional: true, MarkdownDescription: "Calendar month from 1 through 12, required only for `yearly`."},
		"day":           schema.Int64Attribute{Optional: true, MarkdownDescription: "Calendar day from 1 through 31, required only for `yearly`. Must exist in `month`. February 29 is supported."},
		"clock": schema.SingleNestedAttribute{Optional: true, MarkdownDescription: "Local clock for `weekly` and `yearly` only. Omit or set to null for the full calendar day.", Attributes: map[string]schema.Attribute{
			"start_time":       schema.StringAttribute{Required: true, MarkdownDescription: "Start in the parent calendar zone as `HH:MM:SS` from `00:00:00` through `23:59:59`."},
			"duration_seconds": schema.Int64Attribute{Required: true, MarkdownDescription: "Duration of 1 through 86400 wall-clock seconds, ending no later than local midnight."},
		}},
	}}
}

func calendarEntryWriteError(d *diag.Diagnostics, operation string, err error) {
	var api *client.APIError
	if errors.As(err, &api) && api.StatusCode == 409 && api.Code == "calendar_zone_mismatch" {
		d.AddError("Work calendar zone changed", "OnPager returned 409 calendar_zone_mismatch. Refresh the parent calendar and review the local dates and hours before applying a new plan.")
		return
	}
	apiDiagnostic(d, operation, err)
}

func (r *workCalendarEntryResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan workCalendarEntryModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in, err := workCalendarEntryInput(ctx, plan)
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "configure OnPager calendar entry", err)
		return
	}
	v, err := r.client.CreateWorkCalendarEntry(ctx, plan.TeamID.ValueString(), plan.CalendarID.ValueString(), in)
	if validID(v.ID) && v.CalendarID == plan.CalendarID.ValueString() {
		plan.ID = types.StringValue(v.ID)
		plan.Revision = workCalendarNullableInt(v.Revision)
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	}
	if err != nil {
		calendarEntryWriteError(&resp.Diagnostics, "create OnPager calendar entry", err)
		return
	}
	confirmCalendarEntry(ctx, plan, in, v, &resp.Diagnostics)
}

// Compare equivalent instants and unordered weekdays in the same form that
// a subsequent refresh would use. Retain the committed plan on mismatch.
func confirmCalendarEntry(ctx context.Context, plan workCalendarEntryModel, in client.WorkCalendarEntryInput, v client.WorkCalendarEntry, d *diag.Diagnostics) {
	next, err := calendarEntryResult(ctx, plan, v)
	if err != nil {
		apiDiagnostic(d, "store OnPager calendar entry", err)
		return
	}
	actual, err := workCalendarEntryInput(ctx, next)
	if err != nil || !reflect.DeepEqual(in, actual) {
		d.AddError("Unconfirmed calendar entry", "OnPager returned a different configuration after the write. Refresh and review the parent zone and entry before retrying.")
	}
}

func calendarEntryResult(ctx context.Context, prior workCalendarEntryModel, v client.WorkCalendarEntry) (workCalendarEntryModel, error) {
	next, err := workCalendarEntryState(ctx, prior.TeamID.ValueString(), v)
	if err != nil {
		return next, err
	}
	next.StartsAt = workCalendarEquivalentInstant(prior.StartsAt, v.StartsAt)
	next.EndsAt = workCalendarEquivalentInstant(prior.EndsAt, v.EndsAt)
	return next, nil
}
func (r *workCalendarEntryResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state workCalendarEntryModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := r.client.GetWorkCalendarEntry(ctx, state.TeamID.ValueString(), state.CalendarID.ValueString(), state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "read OnPager calendar entry", err)
		return
	}
	next, err := calendarEntryResult(ctx, state, v)
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "read OnPager calendar entry", err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, next)...)
}
func (r *workCalendarEntryResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state workCalendarEntryModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in, err := workCalendarEntryInput(ctx, plan)
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "configure OnPager calendar entry", err)
		return
	}
	v, err := r.client.UpdateWorkCalendarEntry(ctx, state.TeamID.ValueString(), state.CalendarID.ValueString(), state.ID.ValueString(), state.Revision.ValueInt64(), in)
	if err != nil {
		calendarEntryWriteError(&resp.Diagnostics, "update OnPager calendar entry", err)
		return
	}
	plan.ID = state.ID
	plan.Revision = types.Int64Value(v.Revision)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	confirmCalendarEntry(ctx, plan, in, v, &resp.Diagnostics)
}
func (r *workCalendarEntryResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state workCalendarEntryModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteWorkCalendarEntry(ctx, state.TeamID.ValueString(), state.CalendarID.ValueString(), state.ID.ValueString(), state.Revision.ValueInt64()); err != nil {
		apiDiagnostic(&resp.Diagnostics, "delete OnPager calendar entry", err)
	}
}
func (*workCalendarEntryResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	if len(parts) != 3 || !validID(parts[0]) || !validID(parts[1]) || !validID(parts[2]) {
		resp.Diagnostics.AddError("Invalid calendar entry import ID", "Use team_uuid/calendar_uuid/entry_uuid.")
		return
	}
	for i, key := range []string{"team_id", "calendar_id", "id"} {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(key), parts[i])...)
	}
}

func (*workCalendarEntryResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	if !req.Config.Raw.IsFullyKnown() {
		return
	}
	var config workCalendarEntryModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if _, err := workCalendarEntryInput(ctx, config); err != nil {
		apiDiagnostic(&resp.Diagnostics, "configure OnPager calendar entry", err)
	}
}
