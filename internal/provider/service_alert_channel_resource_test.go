package provider_test

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	onpager "github.com/onpager/terraform-provider-onpager/internal/provider"
)

const serviceBindingID = "55555555-5555-4555-8555-555555555555"
const serviceBindingsPath = "/v1/services/" + fService + "/alert-channels"

func serviceBindingState(t *testing.T, s schema.Schema, channel string, revision types.Int64) tfsdk.State {
	t.Helper()
	return valueState(t, s, map[string]attr.Value{
		"id": types.StringValue(serviceBindingID), "service_id": types.StringValue(fService),
		"team_channel_id": types.StringValue(channel), "revision": revision,
	})
}

func TestServiceAlertChannelRead(t *testing.T) {
	for _, tt := range []struct {
		status             int
		body               string
		removed, wantError bool
	}{
		{200, `{"id":"` + serviceBindingID + `","team_channel_id":"` + fOtherTeam + `","revision":5,"availability":"unavailable"}`, false, false},
		{200, `{"id":"` + serviceBindingID + `","team_channel_id":"` + fOtherTeam + `","revision":7}`, false, true},
		{403, `{"error":{"code":"forbidden"}}`, false, true},
		{404, `{"error":{"code":"not_found"}}`, true, false},
		{404, "", false, true},
		{500, `{"error":{"code":"not_found"}}`, false, true},
	} {
		t.Run(fmt.Sprint(tt.status), func(t *testing.T) {
			r := onpager.NewServiceAlertChannelResource()
			s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
				if q.Method != "GET" || q.URL.RequestURI() != serviceBindingsPath+"/"+serviceBindingID {
					t.Error("refresh must use the exact service binding")
				}
				w.Header().Set("ETag", `"5"`)
				w.WriteHeader(tt.status)
				io.WriteString(w, tt.body)
			})
			old := serviceBindingState(t, s, fTeam, types.Int64Value(4))
			resp := resource.ReadResponse{State: old}
			r.Read(t.Context(), resource.ReadRequest{State: old}, &resp)
			if resp.Diagnostics.HasError() != tt.wantError || resp.State.Raw.IsNull() != tt.removed {
				t.Fatal(resp.Diagnostics)
			}
			if tt.wantError && !resp.State.Raw.Equal(old.Raw) {
				t.Error("failed refresh discarded state")
			}
			if !tt.wantError && !tt.removed && !resp.State.Raw.Equal(serviceBindingState(t, s, fOtherTeam, types.Int64Value(5)).Raw) {
				t.Error("the new channel or binding revision was lost")
			}
		})
	}
}

func TestServiceAlertChannelWrites(t *testing.T) {
	for _, tt := range []struct {
		method             string
		status             int
		partial, wantError bool
	}{
		{"POST", 201, true, true},
		{"POST", 409, false, true},
		{"PUT", 200, true, true},
		{"PUT", 403, false, true},
		{"PUT", 404, false, true},
		{"PUT", 409, false, true},
		{"PUT", 412, false, true},
		{"DELETE", 403, false, true},
		{"DELETE", 404, false, false},
		{"DELETE", 412, false, true},
	} {
		t.Run(fmt.Sprint(tt.method, tt.status), func(t *testing.T) {
			r := onpager.NewServiceAlertChannelResource()
			var calls atomic.Int32
			s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
				calls.Add(1)
				if q.Method != tt.method || (tt.method != "POST" && q.Header.Get("If-Match") != `"4"`) {
					t.Error("unsafe precondition or implicit retry")
				}
				if tt.status == 201 {
					w.Header().Set("Location", serviceBindingsPath+"/"+serviceBindingID)
					w.WriteHeader(201)
					return
				}
				w.WriteHeader(tt.status)
				io.WriteString(w, `{"id":"`+fTeam+`","revision":11,"error":{"code":"not_found"}}`)
			})
			old := serviceBindingState(t, s, fTeam, types.Int64Value(4))
			desired := serviceBindingState(t, s, fOtherTeam, types.Int64Unknown())
			plan := tfsdk.Plan{Schema: s, Raw: desired.Raw}
			got, want := old, old
			var failed bool
			switch tt.method {
			case "POST":
				want = tfsdk.State{Schema: s}
				resp := resource.CreateResponse{State: want}
				r.Create(t.Context(), resource.CreateRequest{Plan: plan}, &resp)
				got, failed = resp.State, resp.Diagnostics.HasError()
			case "PUT":
				resp := resource.UpdateResponse{State: old}
				r.Update(t.Context(), resource.UpdateRequest{State: old, Plan: plan}, &resp)
				got, failed = resp.State, resp.Diagnostics.HasError()
			case "DELETE":
				resp := resource.DeleteResponse{State: old}
				r.Delete(t.Context(), resource.DeleteRequest{State: old}, &resp)
				got, failed = resp.State, resp.Diagnostics.HasError()
			}
			if tt.partial {
				want = serviceBindingState(t, s, fOtherTeam, types.Int64Null())
			}
			if failed != tt.wantError || !got.Raw.Equal(want.Raw) || calls.Load() != 1 {
				t.Errorf("unexpected state %v, error %v after %d calls", got.Raw, failed, calls.Load())
			}
		})
	}
}

func TestServiceAlertChannelCreateUnconfirmed(t *testing.T) {
	r := onpager.NewServiceAlertChannelResource()
	keys := make(chan string, 3)
	s := configuredResource(t, r, func(_ http.ResponseWriter, q *http.Request) {
		keys <- q.Header.Get("Idempotency-Key")
		panic(http.ErrAbortHandler)
	})
	desired := serviceBindingState(t, s, fTeam, types.Int64Unknown())
	resp := resource.CreateResponse{State: tfsdk.State{Schema: s}}
	r.Create(t.Context(), resource.CreateRequest{Plan: tfsdk.Plan{Schema: s, Raw: desired.Raw}}, &resp)
	if !resp.Diagnostics.HasError() || !resp.State.Raw.IsNull() || len(keys) != 2 {
		t.Fatal("an unconfirmed create cannot be adopted", resp.Diagnostics)
	}
	key := <-keys
	detail := resp.Diagnostics[0].Detail()
	if key == "" || key != <-keys || !strings.Contains(detail, key) || !strings.Contains(detail, "import") || strings.Contains(detail, "test-token") {
		t.Fatal("recovery requires the original request key and import guidance")
	}
}

func TestServiceAlertChannelMissingRevisionRequiresRefresh(t *testing.T) {
	r := onpager.NewServiceAlertChannelResource()
	s := configuredResource(t, r, func(http.ResponseWriter, *http.Request) {
		t.Error("a missing revision must block writes")
	})
	old := serviceBindingState(t, s, fTeam, types.Int64Null())
	next := serviceBindingState(t, s, fOtherTeam, types.Int64Unknown())
	update := resource.UpdateResponse{State: old}
	r.Update(t.Context(), resource.UpdateRequest{State: old, Plan: tfsdk.Plan{Schema: s, Raw: next.Raw}}, &update)
	del := resource.DeleteResponse{State: old}
	r.Delete(t.Context(), resource.DeleteRequest{State: old}, &del)
	if !update.Diagnostics.HasError() || !del.Diagnostics.HasError() || !update.State.Raw.Equal(old.Raw) || !del.State.Raw.Equal(old.Raw) {
		t.Fatal("an incomplete binding must stay in state until refresh")
	}
	if strings.Contains(update.Diagnostics[0].Detail(), "Idempotency-Key") {
		t.Error("a blocked local update has no request to recover")
	}
}
