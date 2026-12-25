package provider_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

// Exercise Terraform's conversion of map(list(object)) and its treatment of
// an entry's parent zone when only the provider request timezone changes.
func TestWorkCalendarTerraformDeclarations(t *testing.T) {
	terraformPath, err := exec.LookPath("terraform")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TF_ACC_TERRAFORM_PATH", terraformPath)
	t.Setenv("TF_ACC_PROVIDER_NAMESPACE", "onpager")
	prefix := "/v1/teams/" + fTeam + "/work-calendars"
	item := prefix + "/" + fService
	entries := item + "/entries"
	entry := entries + "/" + fOtherTeam
	var mu sync.Mutex
	var calendar client.WorkCalendar
	var exception client.WorkCalendarEntry
	var writes, deletes int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == "DELETE" {
			rev := calendar.Revision
			if r.URL.Path == entry {
				rev = exception.Revision
			} else if r.URL.Path != item {
				t.Errorf("unexpected DELETE %s", r.URL)
			}
			if r.Header.Get("If-Match") != fmt.Sprintf(`"%d"`, rev) {
				t.Error("wrong delete revision")
			}
			deletes++
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var out any
		switch r.URL.RequestURI() {
		case prefix + "/declaration", item + "/declaration":
			if r.Method == "POST" {
				writes++
				if err := json.NewDecoder(r.Body).Decode(&calendar.WorkCalendarInput); err != nil {
					t.Error(err)
				}
				calendar.ID, calendar.TeamID, calendar.Revision, calendar.AggregateRevision = fService, fTeam, 7, 90
			} else if r.Method != "GET" {
				t.Error("calendar should not require an update")
			}
			out = calendar
			w.Header().Set("ETag", `"7"`)
		case entries + "/declaration", entry + "/declaration":
			if r.Method == "POST" || r.Method == "PUT" {
				if r.Method == "PUT" && r.Header.Get("If-Match") != fmt.Sprintf(`"%d"`, exception.Revision) {
					t.Error("wrong entry revision")
				}
				writes++
				var input client.WorkCalendarEntryInput
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
					t.Error(err)
				}
				if input.CalendarZone != "Europe/Berlin" || input.Clock == nil {
					t.Error("entry lost its zone or clock")
				}
				calendar.AggregateRevision++
				exception = client.WorkCalendarEntry{ID: fOtherTeam, CalendarID: fService, Revision: exception.Revision + 1, AggregateRevision: calendar.AggregateRevision, WorkCalendarEntryInput: input}
			} else if r.Method != "GET" {
				t.Error("unexpected entry operation")
			}
			out = exception
			w.Header().Set("ETag", fmt.Sprintf(`"%d"`, exception.Revision))
		default:
			t.Errorf("unexpected editor route %s", r.URL)
			w.WriteHeader(500)
			return
		}
		if r.Method == "POST" {
			w.WriteHeader(201)
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer server.Close()
	config := func(zone string) string {
		return fmt.Sprintf(`terraform {
 required_providers {
  onpager = { source = "onpager/onpager" }
 }
}
provider "onpager" {
 endpoint = %q
 token = "fixture-token"
 timezone = %q
}
resource "onpager_work_calendar" "test" {
 team_id = %q
 name = "Work"
 calendar_zone = "Europe/Berlin"
 base_schedule = { MO = [], TU = [], WE = [], TH = [], FR = [], SA = [], SU = [{start="02:10", end="02:50"}] }
 working_weekend_schedule = { SA = [{start="23:00", end="24:00"}], SU = [] }
}
resource "onpager_work_calendar_entry" "test" {
 team_id = onpager_work_calendar.test.team_id
 calendar_id = onpager_work_calendar.test.id
 calendar_zone = onpager_work_calendar.test.calendar_zone
 name = "Sunday"
 effect = "working"
 rule_type = "weekly"
 weekdays = ["SU", "MO"]
 clock = { start_time="23:59:35", duration_seconds=25 }
}
`, server.URL, zone, fTeam)
	}
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: routingAccFactories(), Steps: []resource.TestStep{
		{Config: config("Pacific/Honolulu"), Check: resource.ComposeTestCheckFunc(resource.TestCheckResourceAttr("onpager_work_calendar.test", "shorten_minutes", "0"), resource.TestCheckResourceAttr("onpager_work_calendar.test", "production_country_code", "RU"), resource.TestCheckResourceAttr("onpager_work_calendar_entry.test", "clock.start_time", "23:59:35"))},
		{Config: config("Asia/Kathmandu"), PlanOnly: true},
		{RefreshState: true},
		{ResourceName: "onpager_work_calendar.test", ImportState: true, ImportStateId: fTeam + "/" + fService, ImportStateVerify: true},
		{ResourceName: "onpager_work_calendar_entry.test", ImportState: true, ImportStateId: fTeam + "/" + fService + "/" + fOtherTeam, ImportStateVerify: true},
		{PreConfig: func() {
			mu.Lock()
			defer mu.Unlock()
			exception.Clock.DurationSeconds = 20
			exception.Revision++
			calendar.AggregateRevision++
			exception.AggregateRevision = calendar.AggregateRevision
		}, Config: config("UTC")},
		{Config: config("Pacific/Honolulu"), PlanOnly: true},
	}})
	mu.Lock()
	defer mu.Unlock()
	if writes != 3 || deletes != 2 {
		t.Fatalf("expected two creates, one drift repair and two deletions, got %d writes and %d deletes", writes, deletes)
	}
}
