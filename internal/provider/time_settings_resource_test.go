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

func timeState(t *testing.T, s schema.Schema, zone types.String, revision types.Int64) tfsdk.State {
	t.Helper()
	return valueState(t, s, map[string]attr.Value{"id": types.StringValue("tenant"), "default_time_zone": zone, "revision": revision})
}

func TestTimeSettingsImportOnlyExplicitUTC(t *testing.T) {
	for _, tt := range []struct {
		id                    string
		configured, wantError bool
	}{
		{"tenant", true, false},
		{"tenant", false, true},
		{"Tenant", true, true},
		{fTeam, true, true},
	} {
		t.Run(fmt.Sprintf("%s/%t", tt.id, tt.configured), func(t *testing.T) {
			r := onpager.NewTimeSettingsResource()
			s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
				if q.Method != "GET" || tt.id != "tenant" {
					t.Error("only a valid import may read the declaration")
				}
				w.Header().Set("ETag", `"7"`)
				fmt.Fprintf(w, `{"configured":%t,"default_time_zone":"UTC","revision":7}`, tt.configured)
			})
			resp := resource.ImportStateResponse{State: tfsdk.State{Schema: s}}
			r.(resource.ResourceWithImportState).ImportState(t.Context(), resource.ImportStateRequest{ID: tt.id}, &resp)
			if resp.Diagnostics.HasError() != tt.wantError {
				t.Fatal(resp.Diagnostics)
			}
			if !tt.wantError && !resp.State.Raw.Equal(timeState(t, s, types.StringValue("UTC"), types.Int64Value(7)).Raw) {
				t.Error("failed to import explicit UTC")
			}
		})
	}
}

func TestTimeSettingsRefreshRequiresConfirmedReset(t *testing.T) {
	for _, tt := range []struct {
		name               string
		status             int
		body               string
		wantError, removed bool
	}{
		{"reset", 200, `{"configured":false,"default_time_zone":"UTC","revision":8}`, false, true},
		{"drift", 200, `{"configured":true,"default_time_zone":"UTC","revision":8}`, false, false},
		{"malformed", 200, `{"default_time_zone":"UTC","revision":8}`, true, false},
		{"missing grant", 403, "", true, false},
		{"missing route", 404, `{"error":{"code":"not_found"}}`, true, false},
		{"server error", 500, "", true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := onpager.NewTimeSettingsResource()
			s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
				if q.Method != "GET" {
					t.Error("refresh must be read only")
				}
				w.Header().Set("ETag", `"8"`)
				w.WriteHeader(tt.status)
				io.WriteString(w, tt.body)
			})
			old := timeState(t, s, types.StringValue("Europe/Berlin"), types.Int64Value(7))
			resp := resource.ReadResponse{State: old}
			r.Read(t.Context(), resource.ReadRequest{State: old}, &resp)
			if resp.Diagnostics.HasError() != tt.wantError || resp.State.Raw.IsNull() != tt.removed {
				t.Fatal("incorrect absence handling", resp.Diagnostics)
			}
			if tt.wantError && !resp.State.Raw.Equal(old.Raw) {
				t.Error("refresh error lost known state")
			}
			if !tt.wantError && !tt.removed && !resp.State.Raw.Equal(timeState(t, s, types.StringValue("UTC"), types.Int64Value(8)).Raw) {
				t.Error("refresh missed explicit UTC drift")
			}
		})
	}
}

func TestTimeSettingsCreateConflictRequiresImport(t *testing.T) {
	r := onpager.NewTimeSettingsResource()
	var calls atomic.Int32
	s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
		calls.Add(1)
		if q.Method != "POST" {
			t.Error("create must use atomic POST")
		}
		w.WriteHeader(409)
		io.WriteString(w, `{"error":{"code":"conflict"}}`)
	})
	plan := timeState(t, s, types.StringValue("UTC"), types.Int64Unknown())
	resp := resource.CreateResponse{State: tfsdk.State{Schema: s}}
	r.Create(t.Context(), resource.CreateRequest{Plan: tfsdk.Plan{Schema: s, Raw: plan.Raw}}, &resp)
	if !resp.Diagnostics.HasError() || !strings.Contains(strings.ToLower(resp.Diagnostics[0].Detail()), "import") || calls.Load() != 1 || !resp.State.Raw.IsNull() {
		t.Fatal("existing declaration must require import", resp.Diagnostics)
	}
}

func TestTimeSettingsCommittedWriteWithoutVerifiedRevision(t *testing.T) {
	for _, method := range []string{"POST", "PUT"} {
		t.Run(method, func(t *testing.T) {
			r := onpager.NewTimeSettingsResource()
			s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
				if q.Method != method {
					t.Error("unexpected request after a malformed receipt")
				}
				if method == "POST" {
					w.WriteHeader(201)
				}
				io.WriteString(w, `{"revision":8}`)
			})
			old := timeState(t, s, types.StringValue("UTC"), types.Int64Value(7))
			next := timeState(t, s, types.StringValue("Europe/Berlin"), types.Int64Unknown())
			plan := tfsdk.Plan{Schema: s, Raw: next.Raw}
			var state tfsdk.State
			var failed bool
			if method == "POST" {
				resp := resource.CreateResponse{State: tfsdk.State{Schema: s}}
				r.Create(t.Context(), resource.CreateRequest{Plan: plan}, &resp)
				state, failed = resp.State, resp.Diagnostics.HasError()
			} else {
				resp := resource.UpdateResponse{State: old}
				r.Update(t.Context(), resource.UpdateRequest{State: old, Plan: plan}, &resp)
				state, failed = resp.State, resp.Diagnostics.HasError()
			}
			want := timeState(t, s, types.StringValue("Europe/Berlin"), types.Int64Null())
			if !failed || !state.Raw.Equal(want.Raw) {
				t.Fatal("malformed receipt lost the committed zone or kept an unsafe revision")
			}
		})
	}
}

func TestTimeSettingsFailedWritesKeepSavedState(t *testing.T) {
	for _, status := range []int{0, 403, 404, 412, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			r := onpager.NewTimeSettingsResource()
			var calls atomic.Int32
			s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
				calls.Add(1)
				if status == 0 || q.Header.Get("If-Match") != `"7"` || q.Method != "PUT" && q.Method != "DELETE" {
					t.Error("unsafe write or implicit read")
					w.WriteHeader(500)
					return
				}
				w.WriteHeader(status)
				io.WriteString(w, `{"error":{"code":"not_found"}}`)
			})
			revision := types.Int64Value(7)
			wantCalls := int32(2)
			if status == 0 {
				revision, wantCalls = types.Int64Null(), 0
			}
			old := timeState(t, s, types.StringValue("UTC"), revision)
			next := timeState(t, s, types.StringValue("Europe/Berlin"), types.Int64Unknown())
			update := resource.UpdateResponse{State: old}
			r.Update(t.Context(), resource.UpdateRequest{State: old, Plan: tfsdk.Plan{Schema: s, Raw: next.Raw}}, &update)
			del := resource.DeleteResponse{State: old}
			r.Delete(t.Context(), resource.DeleteRequest{State: old}, &del)
			if !update.Diagnostics.HasError() || !del.Diagnostics.HasError() || !update.State.Raw.Equal(old.Raw) || !del.State.Raw.Equal(old.Raw) || calls.Load() != wantCalls {
				t.Error("failed update or reset was retried or lost state")
			}
		})
	}
}

func TestTimeSettingsValidateConfig(t *testing.T) {
	r := onpager.NewTimeSettingsResource()
	s := configuredResource(t, r, func(http.ResponseWriter, *http.Request) {
		t.Error("validation must be local")
	})
	for _, tt := range []struct {
		zone    types.String
		invalid bool
	}{
		{types.StringUnknown(), false}, {types.StringValue("UTC"), false},
		{types.StringNull(), true}, {types.StringValue(""), true},
		{types.StringValue("Local"), true}, {types.StringValue("Unknown/Zone"), true},
	} {
		raw := timeState(t, s, tt.zone, types.Int64Null()).Raw
		var resp resource.ValidateConfigResponse
		r.(resource.ResourceWithValidateConfig).ValidateConfig(t.Context(), resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: s, Raw: raw}}, &resp)
		if resp.Diagnostics.HasError() != tt.invalid {
			t.Errorf("unexpected validation for %s: %v", tt.zone, resp.Diagnostics)
		}
	}
}
