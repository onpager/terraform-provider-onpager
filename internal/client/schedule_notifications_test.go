package client_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/onpager/terraform-provider-onpager/internal/client"
)

const initialSummary = `{"revision":1,"oncall_channel_ids":[],"zone":"UTC","time":"17:00","tomorrow":false,"week":false,"weekday":5,"gaps_only":false,"coverage":"rotations","minimum":1}`

func TestScheduleNotificationsUseOwnETagAndStoredClock(t *testing.T) {
	calls := 0
	c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.RequestURI() != "/v1/teams/"+teamID+"/schedules/"+serviceID+"/notifications" {
			t.Errorf("unexpected scope %s", r.URL)
		}
		if r.Method == http.MethodGet && r.Header.Get("If-Match") == "" {
			w.Header().Set("ETag", `"1"`)
			io.WriteString(w, initialSummary)
			return
		}
		var payload map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
			return
		}
		if r.Method != http.MethodPut || r.Header.Get("If-Match") != `"1"` || len(payload) != 10 ||
			string(payload["oncall_channel_ids"]) != `["`+serviceID+`","`+teamID+`"]` ||
			string(payload["reviewer_ids"]) != `["`+teamID+`"]` || string(payload["zone"]) != `"Europe/Berlin"` ||
			string(payload["time"]) != `"00:15"` || string(payload["weekday"]) != "0" ||
			string(payload["tomorrow"]) != "false" || string(payload["week"]) != "true" ||
			string(payload["gaps_only"]) != "true" || string(payload["coverage"]) != `"always"` ||
			string(payload["minimum"]) != "2" {
			t.Errorf("invalid full replacement, If-Match=%q payload=%v", r.Header.Get("If-Match"), payload)
		}
		w.Header().Set("ETag", `"2"`)
		io.WriteString(w, `{"revision":2,"oncall_channel_ids":["`+teamID+`","`+serviceID+`"],"reviewer_ids":["`+teamID+`"],"zone":"Europe/Berlin","time":"00:15","tomorrow":false,"week":true,"weekday":0,"gaps_only":true,"coverage":"always","minimum":2,"local_send":{"time":"23:15","weekday":6},"status":"pending"}`)
	})
	before, err := c.GetScheduleNotifications(t.Context(), teamID, serviceID)
	if err != nil || before.Revision != 1 || before.Committed || before.Time != "17:00" || before.Zone != "UTC" {
		t.Fatalf("initial settings %+v %v", before, err)
	}
	input := client.ScheduleNotificationsInput{
		OncallChannelIDs: []string{serviceID, teamID}, ReviewerIDs: []string{teamID}, Zone: "Europe/Berlin",
		Time: "00:15", Week: true, GapsOnly: true, Coverage: "always", Minimum: 2,
	}
	v, err := c.PutScheduleNotifications(t.Context(), teamID, serviceID, before.Revision, input)
	if err != nil || !v.Committed || v.Revision != 2 || v.Weekday != 0 || v.Time != "00:15" || calls != 2 {
		t.Fatalf("replacement %+v %v, calls=%d", v, err, calls)
	}
}

func TestScheduleNotificationsRejectIncompleteReceiptsAndInvalidCAS(t *testing.T) {
	for _, tc := range []struct{ tag, body string }{
		{`W/"1"`, initialSummary},
		{`"2"`, initialSummary},
		{`"1"`, strings.Replace(initialSummary, `"weekday":5,`, "", 1)},
		{`"1"`, strings.Replace(initialSummary, `"week":false`, `"week":null`, 1)},
		{`"1"`, strings.Replace(initialSummary, `"week":false`, `"week":true,"week":false`, 1)},
		{`"1"`, strings.Replace(initialSummary, `"zone"`, `"ZONE"`, 1)},
		{`"1"`, strings.Replace(initialSummary, "[]", "null", 1)},
		{`"1"`, strings.Replace(initialSummary, "[]", `["`+teamID+`","`+teamID+`"]`, 1)},
		{`"1"`, strings.Replace(initialSummary, "[]", `[],"reviewer_ids":["bad"]`, 1)},
		{`"1"`, strings.Replace(initialSummary, "17:00", "24:00", 1)},
	} {
		c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("ETag", tc.tag)
			io.WriteString(w, tc.body)
		})
		if _, err := c.GetScheduleNotifications(t.Context(), teamID, serviceID); err == nil {
			t.Fatalf("accepted %s %s", tc.tag, tc.body)
		}
	}
}

func TestScheduleNotificationsRejectInvalidScopeAndRevisionBeforeWrite(t *testing.T) {
	c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("invalid scope or revision sent a request")
	})
	in := client.ScheduleNotificationsInput{Zone: "UTC", Time: "13:45", Weekday: 5, Coverage: "rotations", Minimum: 1, OncallChannelIDs: []string{}}
	if _, err := c.GetScheduleNotifications(t.Context(), "invalid", serviceID); err == nil {
		t.Error("expected invalid team UUID to fail")
	}
	if _, err := c.PutScheduleNotifications(t.Context(), teamID, "invalid", 1, in); err == nil {
		t.Error("expected invalid schedule UUID to fail")
	}
	if _, err := c.PutScheduleNotifications(t.Context(), teamID, serviceID, 0, in); err == nil {
		t.Error("expected missing revision to fail")
	}
}

func TestScheduleNotificationsRejectMismatchedSuccessAndDoNotReplay(t *testing.T) {
	for _, status := range []int{200, 403, 404, 409, 412, 422, 428, 503} {
		calls := 0
		c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("ETag", `"1"`)
			w.WriteHeader(status)
			if status == http.StatusOK {
				io.WriteString(w, initialSummary)
				return
			}
			io.WriteString(w, `{"error":{"code":"revision_mismatch","message":"private response"}}`)
		})
		in := client.ScheduleNotificationsInput{Zone: "UTC", Time: "13:45", Weekday: 5, Coverage: "rotations", Minimum: 1, OncallChannelIDs: []string{}}
		v, err := c.PutScheduleNotifications(t.Context(), teamID, serviceID, 1, in)
		var api *client.APIError
		if err == nil || calls != 1 || v.Committed != (status == 200) || strings.Contains(err.Error(), "private") ||
			status != 200 && (!errors.As(err, &api) || api.StatusCode != status) {
			t.Fatalf("status %d: %+v %v, calls=%d", status, v, err, calls)
		}
	}
}

// A profile-local projection of the unsaved defaults cannot confirm an
// explicitly configured UTC clock. Never change the clock to force a write.
func TestScheduleNotificationsRejectProjectedDefaultZone(t *testing.T) {
	calls := 0
	c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("ETag", `"1"`)
		io.WriteString(w, strings.Replace(initialSummary, `"UTC"`, `"Asia/Yekaterinburg"`, 1))
	})
	in := client.ScheduleNotificationsInput{Zone: "UTC", Time: "17:00", Weekday: 5, Coverage: "rotations", Minimum: 1, OncallChannelIDs: []string{}}
	_, err := c.PutScheduleNotifications(t.Context(), teamID, serviceID, 1, in)
	if err == nil || !strings.Contains(err.Error(), "zone") || calls != 1 {
		t.Fatalf("expected a zone diagnostic without another write, got %v after %d requests", err, calls)
	}
}
