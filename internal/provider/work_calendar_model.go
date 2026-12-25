package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

var workCalendarCountryPattern = regexp.MustCompile(`^[A-Z][A-Z0-9_-]{1,15}$`)

var workCalendarInstantPattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{1,6})?(Z|[+-]([01]\d|2[0-3]):[0-5]\d)?$`)

var workCalendarWeekdays = []string{"MO", "TU", "WE", "TH", "FR", "SA", "SU"}
var workCalendarIntervalType = types.ObjectType{AttrTypes: map[string]attr.Type{"start": types.StringType, "end": types.StringType}}
var workCalendarDayType = types.ListType{ElemType: workCalendarIntervalType}
var workCalendarClockTypes = map[string]attr.Type{"start_time": types.StringType, "duration_seconds": types.Int64Type}

type workCalendarInterval struct {
	Start types.String `tfsdk:"start"`
	End   types.String `tfsdk:"end"`
}
type workCalendarModel struct {
	CalendarZone              types.String `tfsdk:"calendar_zone"`
	ShortenMinutes            types.Int64  `tfsdk:"shorten_minutes"`
	ID                        types.String `tfsdk:"id"`
	TeamID                    types.String `tfsdk:"team_id"`
	Name                      types.String `tfsdk:"name"`
	Revision                  types.Int64  `tfsdk:"revision"`
	AggregateRevision         types.Int64  `tfsdk:"aggregate_revision"`
	BaseSchedule              types.Map    `tfsdk:"base_schedule"`
	WorkingWeekendSchedule    types.Map    `tfsdk:"working_weekend_schedule"`
	InheritProductionCalendar types.Bool   `tfsdk:"inherit_production_calendar"`
	ProductionCountryCode     types.String `tfsdk:"production_country_code"`
}
type workCalendarEntryModel struct {
	CalendarZone types.String `tfsdk:"calendar_zone"`
	ID           types.String `tfsdk:"id"`
	TeamID       types.String `tfsdk:"team_id"`
	CalendarID   types.String `tfsdk:"calendar_id"`
	Revision     types.Int64  `tfsdk:"revision"`
	Name         types.String `tfsdk:"name"`
	Effect       types.String `tfsdk:"effect"`
	RuleType     types.String `tfsdk:"rule_type"`
	StartDate    types.String `tfsdk:"start_date"`
	EndDate      types.String `tfsdk:"end_date"`
	StartsAt     types.String `tfsdk:"starts_at"`
	EndsAt       types.String `tfsdk:"ends_at"`
	Weekdays     types.Set    `tfsdk:"weekdays"`
	Month        types.Int64  `tfsdk:"month"`
	Day          types.Int64  `tfsdk:"day"`
	Clock        types.Object `tfsdk:"clock"`
}

func workCalendarIdentity(name, zone string) error {
	if name == "" || name != strings.TrimSpace(name) || strings.ContainsRune(name, 0) || utf8.RuneCountInString(name) > 200 {
		return errors.New("name must have 1 through 200 characters without NUL or surrounding whitespace")
	}
	if err := client.ValidateTimezone(zone); err != nil {
		return errors.New("calendar_zone must be a valid IANA zone")
	}
	return nil
}

// The API sorts and coalesces touching intervals. Reject ambiguous input
// before writing so the ordered list always matches the persisted rule.
func validateCalendarSchedule(schedule client.WorkCalendarSchedule, days []string) error {
	if len(schedule) != len(days) {
		return fmt.Errorf("provide exactly the days %s", strings.Join(days, ", "))
	}
	for _, day := range days {
		intervals := schedule[day]
		if intervals == nil || len(intervals) > 16 {
			return fmt.Errorf("%s requires a list of up to 16 intervals, use [] for a closed day", day)
		}
		previous := ""
		for _, v := range intervals {
			if !workCalendarMinute(v.Start) || (v.End != "24:00" && !workCalendarMinute(v.End)) || v.Start >= v.End || v.Start <= previous {
				return fmt.Errorf("%s requires increasing, non-touching local HH:MM intervals with start before end, only end may be 24:00", day)
			}
			previous = v.End
		}
	}
	return nil
}

func workCalendarMinute(v string) bool {
	t, err := time.Parse("15:04", v)
	return err == nil && t.Format("15:04") == v
}

func workCalendarScheduleInput(ctx context.Context, value types.Map, days []string) (client.WorkCalendarSchedule, error) {
	if value.IsNull() || value.IsUnknown() {
		return nil, errors.New("a complete weekday map is required")
	}
	result := make(client.WorkCalendarSchedule)
	for day, v := range value.Elements() {
		list, ok := v.(types.List)
		if !ok || list.IsNull() || list.IsUnknown() {
			return nil, fmt.Errorf("%s requires an interval list", day)
		}
		var intervals []workCalendarInterval
		if d := list.ElementsAs(ctx, &intervals, false); d.HasError() {
			return nil, fmt.Errorf("could not decode %s intervals", day)
		}
		result[day] = make([]client.WorkCalendarInterval, 0, len(intervals))
		for _, v := range intervals {
			result[day] = append(result[day], client.WorkCalendarInterval{Start: v.Start.ValueString(), End: v.End.ValueString()})
		}
	}
	return result, validateCalendarSchedule(result, days)
}

func workCalendarScheduleState(schedule client.WorkCalendarSchedule, days []string) (types.Map, error) {
	if err := validateCalendarSchedule(schedule, days); err != nil {
		return types.MapNull(workCalendarDayType), err
	}
	result := map[string]attr.Value{}
	for day, intervals := range schedule {
		values := make([]attr.Value, 0, len(intervals))
		for _, v := range intervals {
			values = append(values, types.ObjectValueMust(workCalendarIntervalType.AttrTypes, map[string]attr.Value{"start": types.StringValue(v.Start), "end": types.StringValue(v.End)}))
		}
		result[day] = types.ListValueMust(workCalendarIntervalType, values)
	}
	return types.MapValueMust(workCalendarDayType, result), nil
}

func workCalendarCountryCodeError(value types.String) error {
	if value.IsNull() || value.IsUnknown() {
		return nil
	}
	if !workCalendarCountryPattern.MatchString(value.ValueString()) {
		return errors.New("production_country_code must be a canonical code matching ^[A-Z][A-Z0-9_-]{1,15}$ with no surrounding whitespace")
	}
	return nil
}

func workCalendarSettingsError(m workCalendarModel) error {
	if err := workCalendarIdentity(m.Name.ValueString(), m.CalendarZone.ValueString()); err != nil {
		return err
	}
	switch m.ShortenMinutes.ValueInt64() {
	case 0, 60, 120:
	default:
		return errors.New("shorten_minutes must be 0, 60 or 120")
	}
	return workCalendarCountryCodeError(m.ProductionCountryCode)
}
func workCalendarInput(ctx context.Context, m workCalendarModel) (client.WorkCalendarInput, error) {
	if err := workCalendarSettingsError(m); err != nil {
		return client.WorkCalendarInput{}, err
	}
	base, err := workCalendarScheduleInput(ctx, m.BaseSchedule, workCalendarWeekdays)
	if err != nil {
		return client.WorkCalendarInput{}, fmt.Errorf("base_schedule: %w", err)
	}
	weekend, err := workCalendarScheduleInput(ctx, m.WorkingWeekendSchedule, workCalendarWeekdays[5:])
	if err != nil {
		return client.WorkCalendarInput{}, fmt.Errorf("working_weekend_schedule: %w", err)
	}
	return client.WorkCalendarInput{Name: m.Name.ValueString(), CalendarZone: m.CalendarZone.ValueString(), ShortenMinutes: m.ShortenMinutes.ValueInt64(), BaseSchedule: base, WorkingWeekendSchedule: weekend, InheritProductionCalendar: m.InheritProductionCalendar.ValueBool(), ProductionCountryCode: m.ProductionCountryCode.ValueString()}, nil
}
func workCalendarState(_ context.Context, v client.WorkCalendar) (workCalendarModel, error) {
	m := workCalendarModel{
		ID: types.StringValue(v.ID), TeamID: types.StringValue(v.TeamID), Revision: types.Int64Value(v.Revision), AggregateRevision: types.Int64Value(v.AggregateRevision),
		Name: types.StringValue(v.Name), CalendarZone: types.StringValue(v.CalendarZone), ShortenMinutes: types.Int64Value(v.ShortenMinutes),
		ProductionCountryCode: types.StringValue(v.ProductionCountryCode), InheritProductionCalendar: types.BoolValue(v.InheritProductionCalendar),
	}
	if err := workCalendarSettingsError(m); err != nil {
		return m, err
	}
	var err error
	m.BaseSchedule, err = workCalendarScheduleState(v.BaseSchedule, workCalendarWeekdays)
	if err != nil {
		return m, err
	}
	m.WorkingWeekendSchedule, err = workCalendarScheduleState(v.WorkingWeekendSchedule, workCalendarWeekdays[5:])
	return m, err
}

func workCalendarNullableString(v string) types.String {
	if v == "" {
		return types.StringNull()
	}
	return types.StringValue(v)
}
func workCalendarNullableInt(v int64) types.Int64 {
	if v == 0 {
		return types.Int64Null()
	}
	return types.Int64Value(v)
}
func workCalendarEquivalentInstant(prior types.String, actual string) types.String {
	a, ea := time.Parse(time.RFC3339Nano, prior.ValueString())
	b, eb := time.Parse(time.RFC3339Nano, actual)
	if ea == nil && eb == nil && a.Equal(b) {
		return prior
	}
	return workCalendarNullableString(actual)
}
func workCalendarEntryInput(ctx context.Context, m workCalendarEntryModel) (client.WorkCalendarEntryInput, error) {
	in := client.WorkCalendarEntryInput{CalendarZone: m.CalendarZone.ValueString(), Name: m.Name.ValueString(), Effect: m.Effect.ValueString(), RuleType: m.RuleType.ValueString(), StartDate: m.StartDate.ValueString(), EndDate: m.EndDate.ValueString(), StartsAt: m.StartsAt.ValueString(), EndsAt: m.EndsAt.ValueString(), Month: m.Month.ValueInt64(), Day: m.Day.ValueInt64()}
	if err := workCalendarIdentity(in.Name, in.CalendarZone); err != nil {
		return in, err
	}
	if in.Effect != "working" && in.Effect != "non_working" {
		return in, errors.New("effect must be working or non_working")
	}
	if !m.Weekdays.IsNull() && !m.Weekdays.IsUnknown() {
		if d := m.Weekdays.ElementsAs(ctx, &in.Weekdays, false); d.HasError() {
			return in, errors.New("could not decode weekdays")
		}
		slices.SortFunc(in.Weekdays, func(a, b string) int {
			return slices.Index(workCalendarWeekdays, a) - slices.Index(workCalendarWeekdays, b)
		})
	}
	allowed := map[string]bool{}
	required := []string{}
	switch in.RuleType {
	case "date":
		required = []string{"start_date"}
	case "date_range":
		required = []string{"start_date", "end_date"}
	case "datetime_interval":
		required = []string{"starts_at", "ends_at"}
	case "weekly":
		required = []string{"weekdays"}
		allowed["start_date"] = true
		allowed["end_date"] = true
		allowed["clock"] = true
	case "yearly":
		required = []string{"month", "day"}
		allowed["start_date"] = true
		allowed["end_date"] = true
		allowed["clock"] = true
	default:
		return in, errors.New("unsupported calendar entry rule_type")
	}
	for _, key := range required {
		allowed[key] = true
	}
	supplied := map[string]bool{"start_date": !m.StartDate.IsNull() && !m.StartDate.IsUnknown(), "end_date": !m.EndDate.IsNull() && !m.EndDate.IsUnknown(), "starts_at": !m.StartsAt.IsNull() && !m.StartsAt.IsUnknown(), "ends_at": !m.EndsAt.IsNull() && !m.EndsAt.IsUnknown(), "weekdays": !m.Weekdays.IsNull() && !m.Weekdays.IsUnknown(), "month": !m.Month.IsNull() && !m.Month.IsUnknown(), "day": !m.Day.IsNull() && !m.Day.IsUnknown(), "clock": !m.Clock.IsNull() && !m.Clock.IsUnknown()}
	for key, exists := range supplied {
		if exists && !allowed[key] {
			return in, fmt.Errorf("%s is unsupported for rule_type %s", key, in.RuleType)
		}
	}
	for _, key := range required {
		if !supplied[key] {
			return in, fmt.Errorf("%s is required for rule_type %s", key, in.RuleType)
		}
	}
	for key, value := range map[string]string{"start_date": in.StartDate, "end_date": in.EndDate, "starts_at": in.StartsAt, "ends_at": in.EndsAt} {
		if supplied[key] && value == "" {
			return in, fmt.Errorf("%s must not be empty", key)
		}
	}
	for _, v := range []string{in.StartDate, in.EndDate} {
		if v != "" {
			if d, err := time.Parse(time.DateOnly, v); err != nil || d.Year() < 1 {
				return in, errors.New("calendar dates must use YYYY-MM-DD with year 0001 through 9999")
			}
		}
	}
	if in.StartDate != "" && in.EndDate != "" && in.EndDate < in.StartDate {
		return in, errors.New("end_date must not precede start_date")
	}
	for _, v := range []string{in.StartsAt, in.EndsAt} {
		if v != "" {
			if d, err := time.Parse(time.RFC3339Nano, v); err != nil || !workCalendarInstantPattern.MatchString(v) || d.UTC().Year() < 1 || d.UTC().Year() > 9999 {
				return in, errors.New("timestamps must use RFC3339 with an explicit offset and at most six fractional digits")
			}
		}
	}
	if in.StartsAt != "" && in.EndsAt != "" {
		a, _ := time.Parse(time.RFC3339Nano, in.StartsAt)
		b, _ := time.Parse(time.RFC3339Nano, in.EndsAt)
		if !a.Before(b) {
			return in, errors.New("starts_at must be before ends_at")
		}
	}
	if in.RuleType == "weekly" && len(in.Weekdays) == 0 {
		return in, errors.New("weekly entries require at least one weekday")
	}
	for _, day := range in.Weekdays {
		if !slices.Contains(workCalendarWeekdays, day) {
			return in, errors.New("invalid weekday")
		}
	}
	if in.RuleType == "yearly" {
		if in.Month < 1 || in.Month > 12 || in.Day < 1 || in.Day > 31 {
			return in, errors.New("invalid yearly month/day")
		}
		date := time.Date(2024, time.Month(in.Month), int(in.Day), 0, 0, 0, 0, time.UTC)
		if int64(date.Month()) != in.Month || int64(date.Day()) != in.Day {
			return in, errors.New("invalid yearly month/day")
		}
	}
	if supplied["clock"] {
		fields := m.Clock.Attributes()
		clock := fields["start_time"].(types.String).ValueString()
		seconds := fields["duration_seconds"].(types.Int64).ValueInt64()
		t, err := time.Parse("15:04:05", clock)
		if err != nil || t.Format("15:04:05") != clock || seconds < 1 || seconds > 86400 || int64(t.Hour()*3600+t.Minute()*60+t.Second())+seconds > 86400 {
			return in, errors.New("clock requires local HH:MM:SS and a positive duration_seconds ending by local midnight")
		}
		in.Clock = &client.WorkCalendarClock{StartTime: clock, DurationSeconds: seconds}
	}
	return in, nil
}
func workCalendarEntryState(ctx context.Context, team string, v client.WorkCalendarEntry) (workCalendarEntryModel, error) {
	out := workCalendarEntryModel{CalendarZone: types.StringValue(v.CalendarZone), ID: types.StringValue(v.ID), TeamID: types.StringValue(team), CalendarID: types.StringValue(v.CalendarID), Revision: types.Int64Value(v.Revision), Name: types.StringValue(v.Name), Effect: types.StringValue(v.Effect), RuleType: types.StringValue(v.RuleType), StartDate: workCalendarNullableString(v.StartDate), EndDate: workCalendarNullableString(v.EndDate), StartsAt: workCalendarNullableString(v.StartsAt), EndsAt: workCalendarNullableString(v.EndsAt), Month: workCalendarNullableInt(v.Month), Day: workCalendarNullableInt(v.Day), Weekdays: types.SetNull(types.StringType), Clock: types.ObjectNull(workCalendarClockTypes)}
	if len(v.Weekdays) > 0 {
		value, d := types.SetValueFrom(ctx, types.StringType, v.Weekdays)
		if d.HasError() {
			return out, errors.New("could not store weekdays")
		}
		out.Weekdays = value
	}
	if v.Clock != nil {
		out.Clock = types.ObjectValueMust(workCalendarClockTypes, map[string]attr.Value{"start_time": types.StringValue(v.Clock.StartTime), "duration_seconds": types.Int64Value(v.Clock.DurationSeconds)})
	}
	_, err := workCalendarEntryInput(ctx, out)
	return out, err
}

// temporalParse validates syntax without resolving a local time in any zone.
// A parsed local value is only a civil-clock comparison value, never an instant.
func temporalParse(raw string) (time.Time, bool, error) {
	if at, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return at, true, nil
	}
	at, err := time.Parse("2006-01-02T15:04:05.999999999", raw)
	return at, false, err
}

type temporalBinding struct {
	Input    string `json:"input"`
	Response string `json:"response"`
}
type temporalBindings map[string]temporalBinding

const temporalPrivateKey = "temporal_bindings"

type temporalPrivateReader interface {
	GetKey(context.Context, string) ([]byte, diag.Diagnostics)
}
type temporalPrivateWriter interface {
	SetKey(context.Context, string, []byte) diag.Diagnostics
}

func temporalLoad(ctx context.Context, data temporalPrivateReader, d *diag.Diagnostics) temporalBindings {
	out := temporalBindings{}
	raw, diagnostics := data.GetKey(ctx, temporalPrivateKey)
	d.Append(diagnostics...)
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			d.AddError("Invalid temporal private state", "Could not read the saved server timestamp bindings.")
		}
	}
	return out
}
func (b temporalBindings) store(ctx context.Context, data temporalPrivateWriter, d *diag.Diagnostics) {
	raw, err := json.Marshal(b)
	if err != nil {
		d.AddError("Invalid temporal private state", "Could not store the server timestamp bindings.")
		return
	}
	d.Append(data.SetKey(ctx, temporalPrivateKey, raw)...)
}

// value preserves local configuration by its previous authoritative API instant.
// Only a just-written input may establish a new binding by matching the server's
// returned local clock. Refresh never guesses an offset from the selected zone.
func (b temporalBindings) value(key string, prior types.String, actual string, written bool) types.String {
	out := workCalendarEquivalentInstant(prior, actual)
	input, explicit, err := temporalParse(prior.ValueString())
	response, responseExplicit, responseErr := temporalParse(actual)
	if err == nil && !explicit && responseErr == nil && responseExplicit {
		old, exists := b[key]
		oldAt, oldErr := time.Parse(time.RFC3339Nano, old.Response)
		same := exists && old.Input == prior.ValueString() && oldErr == nil && oldAt.Equal(response)
		if written {
			same = input.Year() == response.Year() && input.Month() == response.Month() && input.Day() == response.Day() && input.Hour() == response.Hour() && input.Minute() == response.Minute() && input.Second() == response.Second() && input.Nanosecond() == response.Nanosecond()
		}
		if same {
			out = prior
		}
	}
	if actual == "" {
		delete(b, key)
	} else {
		b[key] = temporalBinding{Input: out.ValueString(), Response: actual}
	}
	return out
}

func temporalTimezoneAttribute() schema.StringAttribute {
	return schema.StringAttribute{Computed: true, MarkdownDescription: "Explicit provider request timezone last applied to local datetime inputs. Null when the provider timezone is omitted or all inputs have explicit offsets. Changing the explicit provider timezone plans an update for local inputs; refresh alone preserves saved instants. The backend interprets local clocks and reports DST ambiguity or nonexistent times."}
}
func temporalRequestTimezone(zone string, values ...attr.Value) types.String {
	if zone != "" {
		for _, value := range values {
			if temporalUnknown(value) {
				return types.StringUnknown()
			}
			if temporalContainsLocal(value) {
				return types.StringValue(zone)
			}
		}
	}
	return types.StringNull()
}
func temporalContainsLocal(value attr.Value) bool {
	if value == nil || value.IsNull() || value.IsUnknown() {
		return false
	}
	switch v := value.(type) {
	case types.String:
		_, explicit, err := temporalParse(v.ValueString())
		return err == nil && !explicit
	case types.Object:
		for _, child := range v.Attributes() {
			if temporalContainsLocal(child) {
				return true
			}
		}
	case types.Set:
		for _, child := range v.Elements() {
			if temporalContainsLocal(child) {
				return true
			}
		}
	case types.List:
		for _, child := range v.Elements() {
			if temporalContainsLocal(child) {
				return true
			}
		}
	}
	return false
}

func temporalUnknown(value attr.Value) bool {
	if value == nil || value.IsNull() {
		return false
	}
	if value.IsUnknown() {
		return true
	}
	switch v := value.(type) {
	case types.Object:
		for _, child := range v.Attributes() {
			if temporalUnknown(child) {
				return true
			}
		}
	case types.Set:
		for _, child := range v.Elements() {
			if temporalUnknown(child) {
				return true
			}
		}
	case types.List:
		for _, child := range v.Elements() {
			if temporalUnknown(child) {
				return true
			}
		}
	}
	return false
}
