package provider

import (
	"context"
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

func TestWorkCalendarLocalScheduleRoundTrip(t *testing.T) {
	days := client.WorkCalendarSchedule{"MO": {}, "TU": {}, "WE": {}, "TH": {}, "FR": {}, "SA": {{Start: "23:00", End: "24:00"}}, "SU": {{Start: "02:10", End: "02:50"}}}
	input := client.WorkCalendarInput{Name: "Berlin", CalendarZone: "Europe/Berlin", ShortenMinutes: 60, ProductionCountryCode: "RU", BaseSchedule: days, WorkingWeekendSchedule: client.WorkCalendarSchedule{"SA": {}, "SU": {}}}
	model, err := workCalendarState(t.Context(), client.WorkCalendar{WorkCalendarInput: input})
	if err != nil {
		t.Fatal(err)
	}
	got, err := workCalendarInput(t.Context(), model)
	if err != nil || !reflect.DeepEqual(got, input) {
		t.Fatalf("local clock or closed day changed: %+v, %v", got, err)
	}
	for _, bad := range []int64{-1, 1, 30, 119, 180} {
		model.ShortenMinutes = types.Int64Value(bad)
		if _, err = workCalendarInput(t.Context(), model); err == nil {
			t.Errorf("accepted shorten_minutes=%d", bad)
		}
	}
	model.ShortenMinutes = types.Int64Value(120)
	for _, zone := range []string{"", "Local", " Mars", "Unknown/Zone"} {
		model.CalendarZone = types.StringValue(zone)
		if _, err = workCalendarInput(t.Context(), model); err == nil {
			t.Errorf("accepted zone %q", zone)
		}
	}
}

func TestWorkCalendarLocalScheduleValidation(t *testing.T) {
	for _, bad := range []client.WorkCalendarSchedule{
		{"SU": {}}, {"MO": {}, "SU": {}}, {"SA": nil, "SU": {}},
		{"SA": {{Start: "24:00", End: "24:00"}}, "SU": {}},
		{"SA": {{Start: "1:00", End: "24:00"}}, "SU": {}},
		{"SA": {{Start: "11:00", End: "10:00"}}, "SU": {}},
		{"SA": {{Start: "11:00", End: "12:00"}, {Start: "12:00", End: "13:00"}}, "SU": {}},
		{"SA": {{Start: "11:00", End: "13:00"}, {Start: "12:00", End: "14:00"}}, "SU": {}},
		{"SA": {{Start: "11:00", End: "12:00"}, {Start: "09:00", End: "10:00"}}, "SU": {}},
	} {
		if err := validateCalendarSchedule(bad, workCalendarWeekdays[5:]); err == nil {
			t.Errorf("accepted invalid weekend %+v", bad)
		}
	}
}

func TestWorkCalendarClockRoundTrip(t *testing.T) {
	for _, in := range []client.WorkCalendarEntryInput{
		{CalendarZone: "Europe/Berlin", Name: "Leap", RuleType: "yearly", Effect: "working", Month: 2, Day: 29},
		{CalendarZone: "Europe/Berlin", Name: "Day", RuleType: "date", Effect: "working", StartDate: "2027-01-01"},
		{CalendarZone: "Europe/Berlin", Name: "Days", RuleType: "date_range", Effect: "working", StartDate: "2027-01-01", EndDate: "2027-01-02"},
		{CalendarZone: "Europe/Berlin", Name: "DST", RuleType: "yearly", Effect: "working", Month: 3, Day: 31, StartDate: "2024-01-01", EndDate: "2024-12-31", Clock: &client.WorkCalendarClock{StartTime: "10:00:00", DurationSeconds: 3600}},
		{CalendarZone: "Europe/Berlin", Name: "Night", RuleType: "weekly", Effect: "non_working", Weekdays: []string{"MO", "SU"}, Clock: &client.WorkCalendarClock{StartTime: "23:59:35", DurationSeconds: 25}},
		{CalendarZone: "Europe/Berlin", Name: "Instant", RuleType: "datetime_interval", Effect: "working", StartsAt: "2026-03-31T10:00:00.123456Z", EndsAt: "2026-03-31T11:00:00Z"},
	} {
		model, err := workCalendarEntryState(t.Context(), "team", client.WorkCalendarEntry{WorkCalendarEntryInput: in})
		if err != nil {
			t.Fatal(err)
		}
		got, err := workCalendarEntryInput(t.Context(), model)
		if err != nil || !reflect.DeepEqual(got, in) {
			t.Errorf("changed entry: %+v want %+v (%v)", got, in, err)
		}
	}
}

func TestWorkCalendarClockRejectsLossyDeclarations(t *testing.T) {
	base := client.WorkCalendarEntryInput{CalendarZone: "Europe/Berlin", Name: "Night", RuleType: "weekly", Effect: "working", Weekdays: []string{"SU"}}
	for _, clock := range []client.WorkCalendarClock{
		{StartTime: "23:59:35", DurationSeconds: 26}, {StartTime: "24:00:00", DurationSeconds: 1}, {StartTime: "00:00", DurationSeconds: 1}, {StartTime: "00:00:00", DurationSeconds: 0}, {StartTime: "00:00:00", DurationSeconds: 86401},
	} {
		base.Clock = &clock
		if _, err := workCalendarEntryState(t.Context(), "team", client.WorkCalendarEntry{WorkCalendarEntryInput: base}); err == nil {
			t.Errorf("accepted bad clock %+v", clock)
		}
	}
}

func TestWorkCalendarEntryRejectsZeroAndIncompatibleFields(t *testing.T) {
	ctx := context.Background()
	m := workCalendarEntryModel{CalendarZone: types.StringValue("UTC"), Name: types.StringValue("Leap"), Effect: types.StringValue("working"), RuleType: types.StringValue("yearly"), Month: types.Int64Value(2), Day: types.Int64Value(29)}
	if _, err := workCalendarEntryInput(ctx, m); err != nil {
		t.Fatal(err)
	}
	m.Day = types.Int64Value(0)
	if _, err := workCalendarEntryInput(ctx, m); err == nil {
		t.Fatal("explicit zero day accepted")
	}
	m.Day = types.Int64Value(29)
	m.Weekdays = types.SetValueMust(types.StringType, []attr.Value{})
	if _, err := workCalendarEntryInput(ctx, m); err == nil {
		t.Fatal("incompatible explicit empty weekdays accepted")
	}
}
func TestWorkCalendarEquivalentInstantPreservesOffsetAndPrecision(t *testing.T) {
	old := types.StringValue("2026-12-01T05:00:00.123456+05:00")
	got := workCalendarEquivalentInstant(old, "2026-12-01T00:00:00.123456Z")
	if !old.Equal(got) {
		t.Fatal("equivalent instant changed configured representation")
	}
}

func TestWorkCalendarEntryRejectsExplicitEmptyRequiredDate(t *testing.T) {
	m := workCalendarEntryModel{CalendarZone: types.StringValue("UTC"), Name: types.StringValue("Empty"), Effect: types.StringValue("working"), RuleType: types.StringValue("date"), StartDate: types.StringValue("")}
	if _, err := workCalendarEntryInput(context.Background(), m); err == nil {
		t.Fatal("explicit empty required date treated as omission")
	}
}

func TestWorkCalendarEntryRejectsSubMicrosecondInstants(t *testing.T) {
	m := workCalendarEntryModel{CalendarZone: types.StringValue("UTC"), Name: types.StringValue("Precision"), Effect: types.StringValue("working"), RuleType: types.StringValue("datetime_interval"), StartsAt: types.StringValue("2026-12-01T00:00:00.1234567Z"), EndsAt: types.StringValue("2026-12-01T00:00:01Z")}
	if _, err := workCalendarEntryInput(context.Background(), m); err == nil {
		t.Fatal("unsupported precision accepted")
	}
}

func TestWorkCalendarLocalDatetimeInputRejected(t *testing.T) {
	m := workCalendarEntryModel{CalendarZone: types.StringValue("UTC"), Name: types.StringValue("Local"), Effect: types.StringValue("working"), RuleType: types.StringValue("datetime_interval"), StartsAt: types.StringValue("2027-01-04T09:00:00"), EndsAt: types.StringValue("2027-01-04T10:00:00Z")}
	if _, err := workCalendarEntryInput(t.Context(), m); err == nil {
		t.Fatal("missing offset accepted")
	}
}

func TestTemporalRequestTimezonePlansOnlyLocalInputs(t *testing.T) {
	for _, tc := range []struct {
		name, zone string
		value      attr.Value
		want       types.String
	}{
		{"local", "Europe/Moscow", types.StringValue("2027-01-04T09:00:00"), types.StringValue("Europe/Moscow")},
		{"absolute", "Europe/Moscow", types.StringValue("2027-01-04T09:00:00+03:00"), types.StringNull()},
		{"omitted_timezone", "", types.StringValue("2027-01-04T09:00:00"), types.StringNull()},
		{"unknown_input", "Europe/Moscow", types.StringUnknown(), types.StringUnknown()},
		{"source_date", "Europe/Moscow", types.StringValue("2024-01-01"), types.StringNull()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := temporalRequestTimezone(tc.zone, tc.value); !got.Equal(tc.want) {
				t.Fatalf("unexpected timezone plan: %v", got)
			}
		})
	}
}
