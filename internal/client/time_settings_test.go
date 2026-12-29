package client_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onpager/terraform-provider-onpager/internal/client"
)

const inheritedUTC = `{"configured":false,"default_time_zone":"UTC","revision":5}`

func TestTimeSettingsLifecycle(t *testing.T) {
	requests := []struct {
		method, match, input string
		status               int
		tag, output          string
	}{
		{"GET", "", "", 200, `"5"`, inheritedUTC},
		{"POST", "", `{"default_time_zone":"UTC"}`, 201, `"6"`, `{"revision":6}`},
		{"GET", "", "", 200, `"6"`, `{"configured":true,"default_time_zone":"UTC","revision":6}`},
		{"PUT", `"6"`, `{"default_time_zone":"UTC"}`, 200, `"6"`, `{"revision":6}`},
		{"PUT", `"6"`, `{"default_time_zone":"Asia/Kathmandu"}`, 200, `"7"`, `{"revision":7}`},
		{"DELETE", `"7"`, "", 204, "", ""},
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(calls.Add(1)) - 1
		if i >= len(requests) {
			t.Error("unexpected extra request")
			w.WriteHeader(500)
			return
		}
		want := requests[i]
		body, err := io.ReadAll(r.Body)
		if err != nil || r.URL.RequestURI() != "/control/v1/settings/time/configuration" || r.Method != want.method || r.Header.Get("If-Match") != want.match || string(body) != want.input {
			t.Errorf("unexpected request %d: %s %s If-Match=%q body=%s", i, r.Method, r.URL, r.Header.Get("If-Match"), body)
		}
		if r.Header.Get("Onpager-Timezone") != "Europe/Berlin" {
			t.Error("lost provider request override")
		}
		if want.tag != "" {
			w.Header().Set("ETag", want.tag)
		}
		w.WriteHeader(want.status)
		if want.output != "" {
			io.WriteString(w, want.output)
		}
	}))
	defer server.Close()
	c, err := client.New(server.URL+"/control", "fixture", client.WithTimezone("Europe/Berlin"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if v, err := c.GetTimeSettings(ctx); err != nil || v.Configured || v.DefaultTimeZone != "UTC" || v.Revision != 5 {
		t.Fatalf("inherited: %+v %v", v, err)
	}
	if v, err := c.CreateTimeSettings(ctx, "UTC"); err != nil || !v.Committed || v.Revision != 6 {
		t.Fatalf("create: %+v %v", v, err)
	}
	if v, err := c.GetTimeSettings(ctx); err != nil || !v.Configured || v.DefaultTimeZone != "UTC" || v.Revision != 6 {
		t.Fatalf("explicit: %+v %v", v, err)
	}
	if v, err := c.ReplaceTimeSettings(ctx, 6, "UTC"); err != nil || !v.Committed || v.Revision != 6 {
		t.Fatalf("no-op: %+v %v", v, err)
	}
	if v, err := c.ReplaceTimeSettings(ctx, 6, "Asia/Kathmandu"); err != nil || !v.Committed || v.Revision != 7 {
		t.Fatalf("replacement: %+v %v", v, err)
	}
	if err := c.DeleteTimeSettings(ctx, 7); err != nil || int(calls.Load()) != len(requests) {
		t.Fatalf("reset: %d calls, %v", calls.Load(), err)
	}
}

func TestTimeSettingsRejectsIncompleteReads(t *testing.T) {
	for _, tt := range []struct{ name, tag, body string }{
		{"missing flag", `"5"`, `{"default_time_zone":"UTC","revision":5}`},
		{"null flag", `"5"`, `{"configured":null,"default_time_zone":"UTC","revision":5}`},
		{"missing zone", `"5"`, `{"configured":false,"revision":5}`},
		{"invalid zone", `"5"`, `{"configured":true,"default_time_zone":"Local","revision":5}`},
		{"inconsistent default", `"5"`, `{"configured":false,"default_time_zone":"Europe/Berlin","revision":5}`},
		{"revision zero", `"0"`, `{"configured":false,"default_time_zone":"UTC","revision":0}`},
		{"missing tag", "", inheritedUTC},
		{"weak tag", `W/"5"`, inheritedUTC},
		{"different tag", `"6"`, inheritedUTC},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("ETag", tt.tag)
				io.WriteString(w, tt.body)
			})
			if _, err := c.GetTimeSettings(t.Context()); err == nil {
				t.Error("accepted a malformed declaration")
			}
		})
	}
}

func TestTimeSettingsRejectsInvalidWritesLocally(t *testing.T) {
	c := fixtureClient(t, func(w http.ResponseWriter, _ *http.Request) { t.Error("unsafe request sent") })
	for _, zone := range []string{"", "Local", " UTC", "+03:00", "Invalid/Zone"} {
		if _, err := c.CreateTimeSettings(t.Context(), zone); err == nil {
			t.Errorf("accepted zone %q", zone)
		}
	}
	for _, rev := range []int64{-1, 0} {
		if _, err := c.ReplaceTimeSettings(t.Context(), rev, "UTC"); err == nil {
			t.Error("replacement requires a saved revision")
		}
		if err := c.DeleteTimeSettings(t.Context(), rev); err == nil {
			t.Error("reset requires a saved revision")
		}
	}
}

func TestTimeSettingsWriteReceipts(t *testing.T) {
	for _, tt := range []struct{ name, tag, body string }{
		{"missing revision", `"6"`, `{}`},
		{"lower revision", `"4"`, `{"revision":4}`},
		{"tag mismatch", `"7"`, `{"revision":6}`},
		{"weak tag", `W/"6"`, `{"revision":6}`},
		{"truncated JSON", `"6"`, `{"revision":6`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := fixtureClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("ETag", tt.tag)
				io.WriteString(w, tt.body)
			})
			v, err := c.ReplaceTimeSettings(t.Context(), 5, "UTC")
			if err == nil || !v.Committed || v.Revision != 0 {
				t.Errorf("unexpected receipt: %+v, %v", v, err)
			}
		})
	}
}

func TestTimeSettingsLostResetOnlyConfirmsAbsence(t *testing.T) {
	for _, tt := range []struct {
		name, body  string
		status      int
		wantSuccess bool
	}{
		{"confirmed", inheritedUTC, 200, true},
		{"explicit UTC", `{"configured":true,"default_time_zone":"UTC","revision":5}`, 200, false},
		{"invalid declaration", `{"revision":5}`, 200, false},
		{"read denied", "", 403, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch calls.Add(1) {
				case 1:
					if r.Method != "DELETE" || r.Header.Get("If-Match") != `"4"` {
						t.Error("missing original reset precondition")
					}
					panic(http.ErrAbortHandler)
				case 2:
					if r.Method != "GET" || r.Header.Get("If-Match") != "" {
						t.Error("expected read-only confirmation")
					}
					w.Header().Set("ETag", `"5"`)
					w.WriteHeader(tt.status)
					io.WriteString(w, tt.body)
				default:
					t.Error("unexpected retry")
				}
			})
			err := c.DeleteTimeSettings(t.Context(), 4)
			if (err == nil) != tt.wantSuccess || calls.Load() != 2 {
				t.Fatalf("lost response: %d calls, %v", calls.Load(), err)
			}
		})
	}
}

func TestTimeSettingsResetHTTPFailuresNeverRetry(t *testing.T) {
	for _, status := range []int{401, 403, 404, 409, 412, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var calls atomic.Int32
			c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(status)
				io.WriteString(w, `{"error":{"code":"conflict","message":"secret"}}`)
			})
			err := c.DeleteTimeSettings(t.Context(), 4)
			var api *client.APIError
			if !errors.As(err, &api) || api.StatusCode != status || strings.Contains(err.Error(), "secret") || calls.Load() != 1 {
				t.Errorf("unexpected reset result: %d calls, %v", calls.Load(), err)
			}
		})
	}
}
