package client_test

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/onpager/terraform-provider-onpager/internal/client"
)

func TestDirectoryRequestKeyOnlyForCreates(t *testing.T) {
	const key = "9740921b-6307-4a2a-a029-feb31166dd5c"
	calls := 0
	c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		raw, err := io.ReadAll(r.Body)
		if err != nil || strings.Contains(string(raw), key) || strings.Contains(string(raw), "request_id") {
			t.Error("request key leaked into body")
		}
		ids := r.Header.Values("Idempotency-Key")
		if calls <= 4 {
			if len(ids) != 1 || ids[0] != key || r.Method != "POST" {
				t.Error("expected a single keyed POST")
			}
		} else if len(ids) != 0 {
			t.Error("unexpected idempotency header")
		}
		w.WriteHeader(409)
		io.WriteString(w, `{"error":{"code":"idempotency_key_reused","message":"fixture-private"}}`)
	})
	create := func(id string) {
		t.Helper()
		_, a := c.CreateServiceAccount(t.Context(), client.ServiceAccountInput{RequestID: id})
		_, b := c.CreateGroup(t.Context(), client.GroupInput{RequestID: id})
		_, d := c.CreateOIDCGroupMapping(t.Context(), teamID, client.OIDCGroupMappingInput{RequestID: id})
		_, e := c.CreateLocalUser(t.Context(), client.LocalUserInput{RequestID: id, Password: "fixture-private"})
		for _, err := range []error{a, b, d, e} {
			var api *client.APIError
			if err == nil || strings.Contains(err.Error(), "fixture-private") {
				t.Fatal("expected a redacted error")
			}
			if id == key && (!errors.As(err, &api) || api.StatusCode != 409 || api.Code != "idempotency_key_reused") {
				t.Fatal("lost reuse conflict")
			}
		}
	}
	create(key)
	create("")
	_, _ = c.UpdateServiceAccount(t.Context(), teamID, client.ServiceAccountInput{RequestID: key})
	_, _ = c.UpdateOIDCGroupMapping(t.Context(), teamID, serviceID, 2, client.OIDCGroupMappingInput{RequestID: key})
	if calls != 10 {
		t.Fatalf("unexpected replay or missing writes: %d", calls)
	}
	create("00000000-0000-0000-0000-000000000000")
	create("bad-key")
	if calls != 10 {
		t.Fatal("malformed key reached server")
	}
}
