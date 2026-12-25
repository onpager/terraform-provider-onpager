package client_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/onpager/terraform-provider-onpager/internal/client"
)

const testCalendarConfig = `{"name":"Work","calendar_zone":"Europe/Berlin","shorten_minutes":0,"base_schedule":{"MO":[],"TU":[],"WE":[],"TH":[],"FR":[],"SA":[],"SU":[{"start":"02:10","end":"02:50"}]},"working_weekend_schedule":{"SA":[{"start":"23:00","end":"24:00"}],"SU":[]},"production_country_code":"RU","inherit_production_calendar":false}`
const testEntryConfig = `{"name":"Holiday","calendar_zone":"Europe/Berlin","effect":"working","rule_type":"yearly","month":3,"day":31,"clock":{"start_time":"10:00:00","duration_seconds":3600}}`

func TestWorkCalendarIndependentRevisionsAndDirectRoutes(t *testing.T) {
	calls := 0
	c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		index := (calls - 1) % 4
		method := []string{"POST", "GET", "PUT", "DELETE"}[index]
		prefix := "/v1/teams/" + teamID + "/work-calendars"
		rev, id, config := 7, serviceID, testCalendarConfig
		owner := fmt.Sprintf(`"team_id":%q,"retired":false`, teamID)
		if calls > 4 {
			prefix += "/" + serviceID + "/entries"
			rev, id, config = 13, teamID, testEntryConfig
			owner = fmt.Sprintf(`"calendar_id":%q,"calendar_retired":false`, serviceID)
		}
		if index != 0 {
			prefix += "/" + id
		}
		if index != 3 {
			prefix += "/declaration"
		}
		tag := ""
		if index >= 2 {
			tag = fmt.Sprintf(`"%d"`, rev)
		}
		if r.Method != method || r.URL.RequestURI() != prefix || r.Header.Get("If-Match") != tag {
			t.Errorf("got %s %s tag %q, want %s %s tag %q", r.Method, r.URL.RequestURI(), r.Header.Get("If-Match"), method, prefix, tag)
		}
		if method == "DELETE" {
			w.WriteHeader(204)
			return
		}
		if method != "GET" {
			var want, got map[string]any
			if json.Unmarshal([]byte(config), &want) != nil || json.NewDecoder(r.Body).Decode(&got) != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("incomplete or wrapped declaration: %#v", got)
			}
		}
		w.Header().Set("ETag", fmt.Sprintf(`"%d"`, rev))
		if method == "POST" {
			w.WriteHeader(201)
		}
		fmt.Fprintf(w, `{"id":%q,%s,"revision":%d,"aggregate_revision":99,"configuration":%s}`, id, owner, rev, config)
	})
	var in client.WorkCalendarInput
	var entry client.WorkCalendarEntryInput
	if json.Unmarshal([]byte(testCalendarConfig), &in) != nil || json.Unmarshal([]byte(testEntryConfig), &entry) != nil {
		t.Fatal("bad fixture")
	}
	if _, err := c.CreateWorkCalendar(t.Context(), teamID, in); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetWorkCalendar(t.Context(), teamID, serviceID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.UpdateWorkCalendar(t.Context(), teamID, serviceID, 7, in); err != nil {
		t.Fatal(err)
	}
	if err := c.ArchiveWorkCalendar(t.Context(), teamID, serviceID, 7); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateWorkCalendarEntry(t.Context(), teamID, serviceID, entry); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetWorkCalendarEntry(t.Context(), teamID, serviceID, teamID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.UpdateWorkCalendarEntry(t.Context(), teamID, serviceID, teamID, 13, entry); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteWorkCalendarEntry(t.Context(), teamID, serviceID, teamID, 13); err != nil {
		t.Fatal(err)
	}
	if calls != 8 {
		t.Fatalf("unexpected follow-up calls: %d", calls)
	}
}

func TestWorkCalendarErrorsRetainStatusAndNeverRetry(t *testing.T) {
	for _, status := range []int{403, 404, 409, 412} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			calls := 0
			c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.WriteHeader(status)
				json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": "not_found"}})
			})
			err := c.ArchiveWorkCalendar(t.Context(), teamID, serviceID, 7)
			if status == 404 {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				var api *client.APIError
				if !errors.As(err, &api) || api.StatusCode != status {
					t.Fatalf("lost failure %v", err)
				}
			}
			if calls != 1 {
				t.Fatal("mutation retried")
			}
		})
	}
}

func TestWorkCalendarRejectsWrongResponseIdentity(t *testing.T) {
	c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"4"`)
		fmt.Fprintf(w, `{"id":%q,"calendar_id":%q,"revision":4,"aggregate_revision":12,"calendar_retired":false,"configuration":%s}`, teamID, teamID, testEntryConfig)
	})
	if _, err := c.GetWorkCalendarEntry(t.Context(), teamID, serviceID, teamID); err == nil {
		t.Fatal("wrong scope accepted")
	}
}

func TestWorkCalendarRejectsIncompleteDeclarationAndAggregateETag(t *testing.T) {
	for _, tc := range []struct{ name, etag, config string }{
		{"no ETag", "", testCalendarConfig},
		{"aggregate as ETag", `"99"`, testCalendarConfig},
		{"missing explicit zero", `"7"`, strings.Replace(testCalendarConfig, `"shorten_minutes":0,`, "", 1)},
		{"null boolean", `"7"`, strings.Replace(testCalendarConfig, `"inherit_production_calendar":false`, `"inherit_production_calendar":null`, 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("ETag", tc.etag)
				fmt.Fprintf(w, `{"id":%q,"team_id":%q,"revision":7,"aggregate_revision":99,"retired":false,"configuration":%s}`, serviceID, teamID, tc.config)
			})
			if _, err := c.GetWorkCalendar(t.Context(), teamID, serviceID); err == nil {
				t.Fatal("accepted incomplete declaration or wrong ETag")
			}
		})
	}
}
