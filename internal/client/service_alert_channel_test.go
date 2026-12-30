package client_test

import (
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/onpager/terraform-provider-onpager/internal/client"
)

const (
	bindingID    = "55555555-5555-4555-8555-555555555555"
	bindingKey   = "66666666-6666-4666-8666-666666666666"
	bindingsPath = "/v1/services/" + serviceID + "/alert-channels"
	bindingPath  = bindingsPath + "/" + bindingID
	bindingJSON  = `{"id":"` + bindingID + `","team_channel_id":"` + teamID + `","revision":7,"availability":"unavailable"}`
)

func TestServiceAlertChannelRequests(t *testing.T) {
	const input = `{"team_channel_id":"` + teamID + `"}`
	requests := []struct{ method, route, body, match, key string }{
		{"GET", bindingPath, "", "", ""},
		{"POST", bindingsPath, input, "", bindingKey},
		{"PUT", bindingPath, input, `"6"`, bindingKey},
		{"DELETE", bindingPath, "", `"7"`, ""},
	}
	for _, req := range requests {
		t.Run(req.method, func(t *testing.T) {
			var calls atomic.Int32
			c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil || r.Method != req.method || r.URL.RequestURI() != req.route || string(body) != req.body ||
					r.Header.Get("If-Match") != req.match || r.Header.Get("Idempotency-Key") != req.key {
					t.Errorf("unexpected %s %s, body %s, If-Match %q, Idempotency-Key %q", r.Method, r.URL, body, r.Header.Get("If-Match"), r.Header.Get("Idempotency-Key"))
				}
				if calls.Add(1) == 1 && req.key != "" {
					panic(http.ErrAbortHandler) // replay must keep the original key, body and revision
				}
				if req.method == "DELETE" {
					w.WriteHeader(204)
					return
				}
				w.Header().Set("ETag", `"7"`)
				if req.method == "POST" {
					w.Header().Set("Location", bindingPath)
					w.WriteHeader(201)
				}
				io.WriteString(w, bindingJSON)
			})
			var v client.ServiceAlertChannel
			var err error
			var want int32 = 1
			switch req.method {
			case "GET":
				v, err = c.GetServiceAlertChannel(t.Context(), serviceID, bindingID)
			case "POST":
				want = 2
				v, err = c.CreateServiceAlertChannel(t.Context(), serviceID, teamID, bindingKey)
			case "PUT":
				want = 2
				v, err = c.UpdateServiceAlertChannel(t.Context(), serviceID, bindingID, teamID, 6, bindingKey)
			case "DELETE":
				err = c.DeleteServiceAlertChannel(t.Context(), serviceID, bindingID, 7)
			}
			if err != nil || calls.Load() != want || (req.method != "DELETE" && (v.ID != bindingID || v.TeamChannelID != teamID || v.Revision != 7)) {
				t.Fatalf("got %+v after %d calls, error %v", v, calls.Load(), err)
			}
		})
	}
}

func TestServiceAlertChannelRejectsUnsafeRequests(t *testing.T) {
	c := fixtureClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unsafe request reached Control") })
	ctx := t.Context()
	_, badBinding := c.GetServiceAlertChannel(ctx, serviceID, "")
	_, badService := c.CreateServiceAlertChannel(ctx, "../team", teamID, bindingKey)
	_, badChannel := c.CreateServiceAlertChannel(ctx, serviceID, "", bindingKey)
	_, badKey := c.CreateServiceAlertChannel(ctx, serviceID, teamID, "")
	_, badVersion := c.UpdateServiceAlertChannel(ctx, serviceID, bindingID, teamID, 0, bindingKey)
	_, missingID := c.UpdateServiceAlertChannel(ctx, serviceID, "", teamID, 7, bindingKey)
	if badBinding == nil || badService == nil || badChannel == nil || badKey == nil || badVersion == nil || missingID == nil ||
		c.DeleteServiceAlertChannel(ctx, serviceID, bindingID, 0) == nil {
		t.Error("unsafe request was accepted")
	}
}

func TestServiceAlertChannelRejectsInconsistentReceipts(t *testing.T) {
	for _, tt := range []struct{ name, tag, body string }{
		{"foreign ID", `"7"`, `{"id":"` + teamID + `","team_channel_id":"` + teamID + `","revision":7}`},
		{"duplicate ID", `"7"`, `{"id":"` + teamID + `","id":"` + bindingID + `","team_channel_id":"` + teamID + `","revision":7}`},
		{"missing channel", `"7"`, `{"id":"` + bindingID + `","revision":7}`},
		{"missing tag", "", bindingJSON},
		{"foreign tag", `"8"`, bindingJSON},
		{"weak tag", `W/"7"`, bindingJSON},
		{"missing revision", `"7"`, `{"id":"` + bindingID + `","team_channel_id":"` + teamID + `"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := fixtureClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("ETag", tt.tag)
				io.WriteString(w, tt.body)
			})
			if _, err := c.GetServiceAlertChannel(t.Context(), serviceID, bindingID); err == nil {
				t.Error("accepted a malformed read")
			}
			if v, err := c.UpdateServiceAlertChannel(t.Context(), serviceID, bindingID, teamID, 6, bindingKey); err == nil || v.ID != bindingID || v.Revision != 0 {
				t.Errorf("invalid receipt supplied an unsafe ID or revision %+v, %v", v, err)
			}
		})
	}
}

func TestServiceAlertChannelCreatePartialIdentity(t *testing.T) {
	for _, tt := range []struct{ name, location, body, want string }{
		{"location only", bindingPath, "{", bindingID},
		{"body only", "", `{"id":"` + bindingID + `"}`, bindingID},
		{"foreign location", "/v1/services/" + teamID + "/alert-channels/" + bindingID, "{", ""},
		{"disagreeing IDs", bindingsPath + "/" + teamID, bindingJSON, ""},
		{"untrusted URL", "https://example.invalid" + bindingPath, "{", ""},
		{"foreign selection", bindingPath, `{"id":"` + bindingID + `","team_channel_id":"` + serviceID + `","revision":7}`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := fixtureClient(t, func(w http.ResponseWriter, _ *http.Request) {
				if tt.location != "" {
					w.Header().Set("Location", tt.location)
				}
				w.Header().Set("ETag", `"7"`)
				w.WriteHeader(201)
				io.WriteString(w, tt.body)
			})
			if v, err := c.CreateServiceAlertChannel(t.Context(), serviceID, teamID, bindingKey); err == nil || v.ID != tt.want || v.Revision != 0 {
				t.Errorf("unexpected partial receipt %+v, %v", v, err)
			}
		})
	}
}

func TestServiceAlertChannelUpdateChecksSelectionAndRevision(t *testing.T) {
	c := fixtureClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("ETag", `"7"`)
		io.WriteString(w, bindingJSON)
	})
	for _, tt := range []struct {
		channel   string
		revision  int64
		wantError bool
	}{
		{teamID, 7, false}, // An equivalent PUT preserves the binding ETag.
		{teamID, 5, true},
		{teamID, 8, true},
		{serviceID, 6, true},
	} {
		v, err := c.UpdateServiceAlertChannel(t.Context(), serviceID, bindingID, tt.channel, tt.revision, bindingKey)
		if (err != nil) != tt.wantError || v.ID != bindingID || v.TeamChannelID != tt.channel || (tt.wantError && v.Revision != 0) {
			t.Errorf("saved revision %d returned %+v, error %v", tt.revision, v, err)
		}
	}
}

func TestServiceAlertChannelLostDelete(t *testing.T) {
	for _, tt := range []struct {
		status  int
		body    string
		removed bool
	}{
		{404, `{"error":{"code":"not_found"}}`, true},
		{404, "", false},
		{403, "", false},
		{200, bindingJSON, false},
	} {
		t.Run(fmt.Sprint(tt.status), func(t *testing.T) {
			var calls atomic.Int32
			c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.RequestURI() != bindingPath || r.Header.Get("Idempotency-Key") != "" {
					t.Error("verification must use the exact binding")
				}
				if calls.Add(1) == 1 {
					if r.Method != "DELETE" || r.Header.Get("If-Match") != `"6"` {
						t.Error("missing delete precondition")
					}
					panic(http.ErrAbortHandler)
				}
				if r.Method != "GET" || r.Header.Get("If-Match") != "" {
					t.Error("unexpected write during delete verification")
				}
				w.Header().Set("ETag", `"7"`)
				w.WriteHeader(tt.status)
				io.WriteString(w, tt.body)
			})
			err := c.DeleteServiceAlertChannel(t.Context(), serviceID, bindingID, 6)
			if (err == nil) != tt.removed || calls.Load() != 2 {
				t.Fatalf("delete outcome after %d calls, error %v", calls.Load(), err)
			}
		})
	}
}
