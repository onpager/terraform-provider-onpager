package client

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestChannelRequestRecovery(t *testing.T) {
	const key = "65f1c27c-08c4-48ef-9af7-f6581ad0f729"
	for _, tc := range []struct {
		method   string
		status   int
		attempts int
	}{
		{"POST", 0, 2}, {"PUT", 0, 2}, {"PUT", 412, 1}, {"POST", 409, 1}, {"DELETE", 0, 1},
	} {
		t.Run(fmt.Sprint(tc.method, tc.status), func(t *testing.T) {
			var calls atomic.Int32
			tag, id := "", ""
			var body any
			if tc.method != "POST" {
				tag = `"2"`
			}
			if tc.method != "DELETE" {
				id = key
				body = map[string]bool{"alerts": true}
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				raw, err := io.ReadAll(r.Body)
				if err != nil || r.Method != tc.method || r.URL.RequestURI() != "/control/v1/test" || r.Header.Get("Idempotency-Key") != id || r.Header.Get("If-Match") != tag || body != nil && string(raw) != `{"alerts":true}` {
					t.Error("wrong request or replay")
				}
				if tc.status != 0 {
					w.WriteHeader(tc.status)
					return
				}
				if n == 1 {
					panic(http.ErrAbortHandler)
				}
				w.Header().Set("ETag", `"3"`)
				fmt.Fprint(w, `{"revision":3}`)
			}))
			defer server.Close()
			c, _ := New(server.URL+"/control", "test")
			data, status, headers, err := c.channelRequest(t.Context(), tc.method, "/v1/test", body, tag, id)
			if int(calls.Load()) != tc.attempts || (err == nil) != (tc.attempts == 2) {
				t.Fatalf("calls=%d, status=%d err=%v", calls.Load(), status, err)
			}
			if err == nil && (status != 200 || string(data) != `{"revision":3}` || !channelRevision(headers, 3) || channelRevision(headers, 2)) {
				t.Error("bad response or ETag")
			}
		})
	}
}

func TestChannelRequestRecoveryPreservesCommittedLocation(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Content-Length", "58")
			w.Header().Set("Location", "/v1/test/65f1c27c-08c4-48ef-9af7-f6581ad0f729")
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, "{")
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	c, _ := New(server.URL, "test")
	_, status, h, err := c.channelRequest(t.Context(), http.MethodPost, "/v1/test", struct{}{}, "", "65f1c27c-08c4-48ef-9af7-f6581ad0f729")
	if calls.Load() != 2 || status != http.StatusCreated || h.Get("Location") == "" || err == nil {
		t.Fatalf("lost confirmed creation: status=%d err=%v", status, err)
	}
}
