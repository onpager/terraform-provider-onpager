package provider

import (
	"context"
	"math"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

type scheduleNotificationsResource struct{ configuredResource }

type scheduleNotificationsModel struct {
	ID         types.String `tfsdk:"id"`
	TeamID     types.String `tfsdk:"team_id"`
	ScheduleID types.String `tfsdk:"schedule_id"`
	Channels   types.Set    `tfsdk:"oncall_channel_ids"`
	Zone       types.String `tfsdk:"zone"`
	Time       types.String `tfsdk:"time"`
	Tomorrow   types.Bool   `tfsdk:"tomorrow"`
	Week       types.Bool   `tfsdk:"week"`
	Weekday    types.Int64  `tfsdk:"weekday"`
	GapsOnly   types.Bool   `tfsdk:"gaps_only"`
	Coverage   types.String `tfsdk:"coverage"`
	Minimum    types.Int64  `tfsdk:"minimum"`
	Reviewers  types.Set    `tfsdk:"reviewer_ids"`
	Revision   types.Int64  `tfsdk:"revision"`
}

func NewScheduleNotificationsResource() resource.Resource { return &scheduleNotificationsResource{} }

func (*scheduleNotificationsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_schedule_notifications"
}

func (*scheduleNotificationsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := scheduleSectionAttributes()
	attrs["zone"] = schema.StringAttribute{Required: true, MarkdownDescription: "IANA time zone for the send clock and summary dates, such as `UTC` or `Europe/Berlin`. OnPager applies daylight saving rules."}
	attrs["time"] = schema.StringAttribute{Required: true, MarkdownDescription: "Local send time in `zone` using the 24-hour `HH:MM` format, from `00:00` through `23:59`."}
	attrs["tomorrow"] = schema.BoolAttribute{Required: true, MarkdownDescription: "Send a daily summary covering the following day. Requires a selected team channel when true."}
	attrs["week"] = schema.BoolAttribute{Required: true, MarkdownDescription: "Send a weekly summary covering the following Monday through Sunday. Requires a selected team channel when true."}
	attrs["weekday"] = schema.Int64Attribute{Required: true, Validators: []validator.Int64{integerRange{0, 6}}, MarkdownDescription: "Day to send the weekly summary, from 0 (Sunday) through 6 (Saturday). Required even when `week` is false."}
	attrs["gaps_only"] = schema.BoolAttribute{Required: true, MarkdownDescription: "Send summaries only when the schedule falls below the required coverage."}
	attrs["coverage"] = schema.StringAttribute{Required: true, Validators: []validator.String{enumRule{"rotations", "calendar", "always"}}, MarkdownDescription: "Check `rotations` during rotation windows, `calendar` during working hours in the schedule's linked work calendar, or `always` across the full interval."}
	attrs["minimum"] = schema.Int64Attribute{Required: true, Validators: []validator.Int64{integerRange{1, math.MaxInt64}}, MarkdownDescription: "Minimum number of people required on call during the selected coverage intervals. Must be at least 1."}
	attrs["reviewer_ids"] = schema.SetAttribute{
		Optional: true, Computed: true, ElementType: types.StringType, Default: setdefault.StaticValue(types.SetValueMust(types.StringType, nil)),
		Validators:          []validator.Set{scheduleSelectionRule{}},
		MarkdownDescription: "Complete set of up to 100 distinct nonzero canonical lowercase user UUIDs for schedule conflict notifications. Reviewers must be team members with `schedule_planning.manage`. Omission, null and `[]` select no reviewers. Reviewers are independent of summary channels.",
	}
	attrs["revision"] = schema.Int64Attribute{Computed: true, MarkdownDescription: "Independent notification settings revision, initially 1. PUT sends this number as a strong `If-Match` ETag. Stale writes return HTTP 412 and require a new plan."}
	resp.Schema = schema.Schema{MarkdownDescription: "Manage a schedule's next-day and next-week summaries, coverage checks and conflict reviewers.", Attributes: attrs}
}

func (*scheduleNotificationsResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var v scheduleNotificationsModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &v)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !v.Channels.IsUnknown() && !v.Channels.IsNull() && len(v.Channels.Elements()) == 0 && (v.Tomorrow.ValueBool() || v.Week.ValueBool()) {
		resp.Diagnostics.AddAttributeError(path.Root("oncall_channel_ids"), "Missing summary channels", "Select an on-call team channel when tomorrow or week is true.")
	}
	if !v.Zone.IsUnknown() && !v.Zone.IsNull() && client.ValidateTimezone(v.Zone.ValueString()) != nil {
		resp.Diagnostics.AddAttributeError(path.Root("zone"), "Invalid summary time zone", "Use an IANA time zone name.")
	}
	if !v.Time.IsUnknown() && !v.Time.IsNull() && !client.ValidScheduleNotificationTime(v.Time.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("time"), "Invalid summary send time", "Use the 24-hour HH:MM format.")
	}
}

func (v scheduleNotificationsModel) identity() diag.Diagnostics {
	return scheduleSectionIdentity(v.ID, v.TeamID, v.ScheduleID)
}

func (v scheduleNotificationsModel) input(ctx context.Context, d *diag.Diagnostics) client.ScheduleNotificationsInput {
	var in client.ScheduleNotificationsInput
	for _, field := range []attr.Value{v.Channels, v.Zone, v.Time, v.Tomorrow, v.Week, v.Weekday, v.GapsOnly, v.Coverage, v.Minimum} {
		if field.IsNull() || field.IsUnknown() {
			d.AddError("Incomplete schedule notifications", "All required summary settings must be known and non-null before applying.")
			return in
		}
	}
	in = client.ScheduleNotificationsInput{
		Zone: v.Zone.ValueString(), Time: v.Time.ValueString(), Tomorrow: v.Tomorrow.ValueBool(), Week: v.Week.ValueBool(),
		Weekday: v.Weekday.ValueInt64(), GapsOnly: v.GapsOnly.ValueBool(), Coverage: v.Coverage.ValueString(), Minimum: v.Minimum.ValueInt64(),
	}
	d.Append(v.Channels.ElementsAs(ctx, &in.OncallChannelIDs, false)...)
	if !v.Reviewers.IsNull() {
		d.Append(v.Reviewers.ElementsAs(ctx, &in.ReviewerIDs, false)...)
	}
	if !d.HasError() {
		slices.Sort(in.OncallChannelIDs)
		slices.Sort(in.ReviewerIDs)
		if err := in.Validate(); err != nil {
			d.AddError("Invalid schedule notifications", err.Error())
		}
	}
	return in
}

func (r *scheduleNotificationsResource) save(ctx context.Context, plan tfsdk.Plan, old *scheduleNotificationsModel, state *tfsdk.State, d *diag.Diagnostics) {
	var v scheduleNotificationsModel
	d.Append(plan.Get(ctx, &v)...)
	if d.HasError() {
		return
	}
	d.Append(v.identity()...)
	in := v.input(ctx, d)
	if d.HasError() {
		return
	}
	team, schedule := v.TeamID.ValueString(), v.ScheduleID.ValueString()
	var revision int64
	if old == nil {
		current, err := r.client.GetScheduleNotifications(ctx, team, schedule)
		if err != nil {
			apiDiagnostic(d, "read existing OnPager schedule notifications", err)
			return
		}
		if len(current.OncallChannelIDs) != 0 || len(current.ReviewerIDs) != 0 {
			d.AddError("Schedule notifications require import", "This schedule already has selected team channels or reviewers. Import team_id/schedule_id before applying, even when summaries are disabled.")
			return
		}
		revision = current.Revision
	} else {
		d.Append(old.identity()...)
		if !v.TeamID.Equal(old.TeamID) || !v.ScheduleID.Equal(old.ScheduleID) {
			d.AddError("Schedule notification scope changed", "Changing team_id or schedule_id requires replacement.")
		}
		if d.HasError() {
			return
		}
		revision = old.Revision.ValueInt64()
	}
	result, err := r.client.PutScheduleNotifications(ctx, team, schedule, revision, in)
	if result.Committed {
		// Persist the intended configuration even if the successful receipt was incomplete.
		v.ID = types.StringValue(team + "/" + schedule)
		v.Revision = types.Int64Null()
		if result.Revision > 0 {
			v.Revision = types.Int64Value(result.Revision)
		}
		d.Append(state.Set(ctx, v)...)
	}
	if err != nil {
		apiDiagnostic(d, "save OnPager schedule notifications", err)
	}
}

func (r *scheduleNotificationsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.save(ctx, req.Plan, nil, &resp.State, &resp.Diagnostics)
}

func (r *scheduleNotificationsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var old scheduleNotificationsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &old)...)
	if !resp.Diagnostics.HasError() {
		r.save(ctx, req.Plan, &old, &resp.State, &resp.Diagnostics)
	}
}

func (r *scheduleNotificationsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var v scheduleNotificationsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &v)...)
	resp.Diagnostics.Append(v.identity()...)
	if resp.Diagnostics.HasError() {
		return
	}
	current, err := r.client.GetScheduleNotifications(ctx, v.TeamID.ValueString(), v.ScheduleID.ValueString())
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "read OnPager schedule notifications", err)
		return
	}
	v.Revision = types.Int64Value(current.Revision)
	v.Zone, v.Time = types.StringValue(current.Zone), types.StringValue(current.Time)
	v.Tomorrow, v.Week = types.BoolValue(current.Tomorrow), types.BoolValue(current.Week)
	v.Weekday, v.GapsOnly = types.Int64Value(current.Weekday), types.BoolValue(current.GapsOnly)
	v.Coverage, v.Minimum = types.StringValue(current.Coverage), types.Int64Value(current.Minimum)
	var d diag.Diagnostics
	v.Channels, d = types.SetValueFrom(ctx, types.StringType, current.OncallChannelIDs)
	resp.Diagnostics.Append(d...)
	v.Reviewers, d = types.SetValueFrom(ctx, types.StringType, append([]string{}, current.ReviewerIDs...))
	resp.Diagnostics.Append(d...)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, v)...)
	}
}

func (r *scheduleNotificationsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var v scheduleNotificationsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &v)...)
	resp.Diagnostics.Append(v.identity()...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Release all recipients. Rotation coverage needs no linked work calendar.
	cleared := client.ScheduleNotificationsInput{
		OncallChannelIDs: []string{}, Zone: v.Zone.ValueString(), Time: v.Time.ValueString(), Weekday: v.Weekday.ValueInt64(),
		GapsOnly: v.GapsOnly.ValueBool(), Coverage: "rotations", Minimum: v.Minimum.ValueInt64(),
	}
	_, err := r.client.PutScheduleNotifications(ctx, v.TeamID.ValueString(), v.ScheduleID.ValueString(), v.Revision.ValueInt64(), cleared)
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "disable OnPager schedule notifications", err)
	}
}

func (*scheduleNotificationsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	if len(parts) != 2 || !validID(parts[0]) || !validID(parts[1]) {
		resp.Diagnostics.AddError("Invalid schedule notifications import ID", "Use team_id/schedule_id with nonzero canonical lowercase UUIDs.")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, scheduleNotificationsModel{
		ID: types.StringValue(req.ID), TeamID: types.StringValue(parts[0]), ScheduleID: types.StringValue(parts[1]),
		Channels: types.SetNull(types.StringType), Reviewers: types.SetNull(types.StringType),
	})...)
}
