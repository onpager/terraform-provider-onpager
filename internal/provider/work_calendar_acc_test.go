package provider_test

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/onpager/terraform-provider-onpager/internal/client"
	onpager "github.com/onpager/terraform-provider-onpager/internal/provider"
)

// TestAccWorkCalendars only creates passive configuration and never sends alerts.
func TestAccWorkCalendars(t *testing.T) {
	if os.Getenv("TF_ACC") != "1" {
		t.Skip("set TF_ACC=1 with explicit local OnPager API settings")
	}
	endpoint, token := os.Getenv("ONPAGER_ACC_ENDPOINT"), os.Getenv("ONPAGER_ACC_TOKEN")
	if endpoint == "" || token == "" {
		t.Fatal("set ONPAGER_ACC_ENDPOINT and ONPAGER_ACC_TOKEN")
	}
	t.Setenv("ONPAGER_ENDPOINT", endpoint)
	t.Setenv("ONPAGER_TOKEN", token)
	t.Setenv("TF_ACC_PROVIDER_NAMESPACE", "onpager")
	c, err := client.New(endpoint, token)
	if err != nil {
		t.Fatal(err)
	}
	suffix := make([]byte, 6)
	if _, err = rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	prefix := fmt.Sprintf("tfacc-%x", suffix)
	var teamID, calendarID, entryID, siblingID string
	ctx := t.Context()
	config := func(updated bool, variant string) string {
		name := prefix + "-calendar"
		rule := `rule_type = "date"
 start_date = "2027-05-01"`
		if updated {
			name += "-updated"
			rule = `rule_type = "weekly"
 weekdays = ["MO", "WE"]
 start_date = "2027-01-01"
 end_date = "2027-12-31"
 clock = { start_time = "00:00:00", duration_seconds = 3601 }`
		}
		if variant != "" {
			rule = variant
		}
		return fmt.Sprintf(`terraform {
 required_providers {
  onpager = { source = "onpager/onpager" }
 }
}
provider "onpager" { timezone = "UTC" }
resource "onpager_team" "calendar" { name = %q }
resource "onpager_work_calendar" "main" {
 team_id = onpager_team.calendar.id
 name = %q
 calendar_zone = "Europe/Berlin"
 shorten_minutes = 60
 base_schedule = { MO = [{start="09:00",end="17:00"}], TU=[], WE=[], TH=[], FR=[], SA=[], SU=[{start="18:00",end="24:00"}] }
 working_weekend_schedule = { SA = [], SU = [] }
}
resource "onpager_work_calendar_entry" "main" {
 team_id = onpager_team.calendar.id
 calendar_id = onpager_work_calendar.main.id
 calendar_zone = onpager_work_calendar.main.calendar_zone
 name = %q
 effect = "non_working"
 %s
}
`, prefix+"-team", name, prefix+"-exception", rule)
	}
	capture := func(s *terraform.State) error {
		teamID = s.RootModule().Resources["onpager_team.calendar"].Primary.ID
		calendarID = s.RootModule().Resources["onpager_work_calendar.main"].Primary.ID
		entryID = s.RootModule().Resources["onpager_work_calendar_entry.main"].Primary.ID
		return nil
	}
	parentImport := func(*terraform.State) (string, error) { return teamID + "/" + calendarID, nil }
	entryImport := func(*terraform.State) (string, error) { return teamID + "/" + calendarID + "/" + entryID, nil }
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: map[string]func() (tfprotov6.ProviderServer, error){"onpager": providerserver.NewProtocol6WithError(onpager.New("test")())},
		CheckDestroy: func(*terraform.State) error {
			v, err := c.GetWorkCalendar(context.Background(), teamID, calendarID)
			if err != nil {
				return err
			}
			if !v.Retired {
				return fmt.Errorf("calendar destroy did not retain retired UUID")
			}
			if _, err = c.GetWorkCalendarEntry(context.Background(), teamID, calendarID, entryID); !client.IsNotFound(err) {
				return fmt.Errorf("managed entry was not deleted: %v", err)
			}
			if siblingID != "" {
				if _, err = c.GetWorkCalendarEntry(context.Background(), teamID, calendarID, siblingID); err != nil {
					return fmt.Errorf("archive erased unmanaged sibling: %w", err)
				}
			}
			return nil
		},
		Steps: []resource.TestStep{
			{Config: config(false, ""), Check: resource.ComposeTestCheckFunc(resource.TestCheckResourceAttr("onpager_work_calendar.main", "inherit_production_calendar", "false"), capture)},
			// Entry creation happens after the parent create response and advances
			// aggregate_revision. Refresh the saved parent snapshot before comparing
			// every imported attribute, including both independent revision fields.
			{RefreshState: true},
			{ResourceName: "onpager_work_calendar.main", ImportState: true, ImportStateIdFunc: parentImport, ImportStateVerify: true},
			{ResourceName: "onpager_work_calendar_entry.main", ImportState: true, ImportStateIdFunc: entryImport, ImportStateVerify: true},
			{PreConfig: func() {
				parent, err := c.GetWorkCalendar(ctx, teamID, calendarID)
				if err != nil {
					t.Fatal(err)
				}
				entry, err := c.GetWorkCalendarEntry(ctx, teamID, calendarID, entryID)
				if err != nil {
					t.Fatal(err)
				}
				sibling, err := c.CreateWorkCalendarEntry(ctx, teamID, calendarID, client.WorkCalendarEntryInput{CalendarZone: parent.CalendarZone, Name: prefix + "-unmanaged", Effect: "working", RuleType: "yearly", Month: 2, Day: 29})
				if err != nil {
					t.Fatal(err)
				}
				siblingID = sibling.ID
				fresh, err := c.GetWorkCalendar(ctx, teamID, calendarID)
				if err != nil {
					t.Fatal(err)
				}
				if fresh.Revision != parent.Revision || fresh.AggregateRevision <= parent.AggregateRevision {
					t.Fatal("sibling changed settings revision or did not invalidate aggregate")
				}
				other, err := c.GetWorkCalendarEntry(ctx, teamID, calendarID, entryID)
				if err != nil || other.Revision != entry.Revision {
					t.Fatal("sibling changed entry revision")
				}
			}, Config: config(true, ""), Check: resource.ComposeTestCheckFunc(resource.TestCheckResourceAttr("onpager_work_calendar_entry.main", "clock.duration_seconds", "3601"), func(*terraform.State) error {
				_, err := c.GetWorkCalendarEntry(ctx, teamID, calendarID, siblingID)
				return err
			})},
			{ResourceName: "onpager_work_calendar_entry.main", ImportState: true, ImportStateIdFunc: entryImport, ImportStateVerify: true},
			{Config: config(true, ""), PlanOnly: true},
			{PreConfig: func() {
				parent, err := c.GetWorkCalendar(ctx, teamID, calendarID)
				if err != nil {
					t.Fatal(err)
				}
				in := parent.WorkCalendarInput
				in.Name = prefix + "-external"
				if _, err = c.UpdateWorkCalendar(ctx, teamID, calendarID, parent.Revision, in); err != nil {
					t.Fatal(err)
				}
			}, Config: config(true, "")},

			{Config: config(true, `rule_type = "date_range"
 start_date = "2027-12-24"
 end_date = "2027-12-26"`)},
			{Config: config(true, `rule_type = "datetime_interval"
 starts_at = "2027-12-24T05:00:00.123456+05:00"
 ends_at = "2027-12-24T05:00:01.123456+05:00"`)},
			{Config: config(true, `rule_type = "datetime_interval"
 starts_at = "2027-12-24T05:00:00.123456+05:00"
 ends_at = "2027-12-24T05:00:01.123456+05:00"`), PlanOnly: true},
			{Config: config(true, `rule_type = "yearly"
 month = 2
 day = 29
 clock = { start_time = "23:59:59", duration_seconds = 1 }`)},
			{ResourceName: "onpager_work_calendar_entry.main", ImportState: true, ImportStateIdFunc: entryImport, ImportStateVerify: true},
			{Config: config(true, `rule_type = "yearly"
 month = 2
 day = 29
 clock = { start_time = "23:59:59", duration_seconds = 1 }`), PlanOnly: true},
		},
	})
}

// Request timezone changes must not rewrite calendar-local declarations.
func TestAccCalendarRequestTimezone(t *testing.T) {
	c, prefix := routingAccSetup(t)
	var team, calendar, entry string
	config := func(zone string) string {
		return strings.Replace(routingAccHeader, `provider "onpager" {}`, fmt.Sprintf(`provider "onpager" { timezone = %q }`, zone), 1) + fmt.Sprintf(`
resource "onpager_team" "timezone" { name = %q }
resource "onpager_work_calendar" "timezone" {
 team_id = onpager_team.timezone.id
 name = %q
 calendar_zone = "Europe/Berlin"
 base_schedule = { MO=[], TU=[], WE=[], TH=[], FR=[], SA=[], SU=[{start="02:10", end="02:50"}] }
 working_weekend_schedule = { SA=[{start="23:00", end="24:00"}], SU=[] }
}
resource "onpager_work_calendar_entry" "timezone" {
 team_id = onpager_team.timezone.id
 calendar_id = onpager_work_calendar.timezone.id
 calendar_zone = onpager_work_calendar.timezone.calendar_zone
 name = %q
 effect = "working"
 rule_type = "yearly"
 month = 3
 day = 31
 start_date = "2024-01-01"
 end_date = "2024-12-31"
 clock = { start_time="10:00:00", duration_seconds=3600 }
}
`, prefix, prefix, prefix)
	}
	check := func(s *terraform.State) error {
		team = s.RootModule().Resources["onpager_team.timezone"].Primary.ID
		calendar = s.RootModule().Resources["onpager_work_calendar.timezone"].Primary.ID
		entry = s.RootModule().Resources["onpager_work_calendar_entry.timezone"].Primary.ID
		v, err := c.GetWorkCalendarEntry(t.Context(), team, calendar, entry)
		if err != nil {
			return err
		}
		if v.CalendarZone != "Europe/Berlin" || v.Clock == nil || v.Clock.StartTime != "10:00:00" || v.Clock.DurationSeconds != 3600 {
			return fmt.Errorf("changed local calendar rule")
		}
		parent, err := c.GetWorkCalendar(t.Context(), team, calendar)
		if err != nil {
			return err
		}
		if parent.CalendarZone != "Europe/Berlin" || len(parent.BaseSchedule["SU"]) != 1 || parent.BaseSchedule["SU"][0].Start != "02:10" || parent.ShortenMinutes != 0 {
			return fmt.Errorf("changed local calendar settings")
		}
		return nil
	}
	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: routingAccFactories(), Steps: []resource.TestStep{
		{Config: config("Pacific/Honolulu"), Check: check},
		{Config: config("Asia/Kathmandu"), PlanOnly: true},
		{RefreshState: true},
		{ResourceName: "onpager_work_calendar.timezone", ImportState: true, ImportStateVerify: true, ImportStateIdFunc: func(*terraform.State) (string, error) { return team + "/" + calendar, nil }},
		{ResourceName: "onpager_work_calendar_entry.timezone", ImportState: true, ImportStateVerify: true, ImportStateIdFunc: func(*terraform.State) (string, error) { return team + "/" + calendar + "/" + entry, nil }},
		{PreConfig: func() {
			v, err := c.GetWorkCalendarEntry(t.Context(), team, calendar, entry)
			if err != nil {
				t.Fatal(err)
			}
			parent, err := c.GetWorkCalendar(t.Context(), team, calendar)
			if err != nil {
				t.Fatal(err)
			}
			unchanged, err := c.UpdateWorkCalendarEntry(t.Context(), team, calendar, entry, v.Revision, v.WorkCalendarEntryInput)
			if err != nil || unchanged.Revision != v.Revision || unchanged.AggregateRevision != parent.AggregateRevision {
				t.Fatalf("entry no-op changed revisions: %v", err)
			}
			settings := parent.WorkCalendarInput
			settings.CalendarZone = "UTC"
			updated, err := c.UpdateWorkCalendar(t.Context(), team, calendar, parent.Revision, settings)
			if err != nil {
				t.Fatal(err)
			}
			input := v.WorkCalendarEntryInput
			_, err = c.UpdateWorkCalendarEntry(t.Context(), team, calendar, entry, v.Revision, input)
			var api *client.APIError
			if !errors.As(err, &api) || api.StatusCode != 409 || api.Code != "calendar_zone_mismatch" {
				t.Fatalf("expected zone conflict, got %v", err)
			}
			after, err := c.GetWorkCalendarEntry(t.Context(), team, calendar, entry)
			if err != nil || after.Revision != v.Revision || after.AggregateRevision != updated.AggregateRevision || after.CalendarZone != "UTC" {
				t.Fatalf("zone conflict changed the entry or hid parent drift: %v", err)
			}
			if _, err = c.UpdateWorkCalendar(t.Context(), team, calendar, updated.Revision, parent.WorkCalendarInput); err != nil {
				t.Fatal(err)
			}
			input.Clock.StartTime = "11:00:01"
			if _, err = c.UpdateWorkCalendarEntry(t.Context(), team, calendar, entry, v.Revision, input); err != nil {
				t.Fatal(err)
			}
			if _, err = c.UpdateWorkCalendarEntry(t.Context(), team, calendar, entry, v.Revision, input); !errors.As(err, &api) || api.StatusCode != 412 {
				t.Fatalf("expected stale entry conflict, got %v", err)
			}
		}, Config: config("Asia/Kathmandu"), Check: check},
		{Config: config("Pacific/Honolulu"), PlanOnly: true},
	}})
}
