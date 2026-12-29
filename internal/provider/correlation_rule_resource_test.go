package provider_test

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	onpager "github.com/onpager/terraform-provider-onpager/internal/provider"
)

func correlationValues() map[string]attr.Value {
	return map[string]attr.Value{
		"id": types.StringValue(fTeam), "revision": types.Int64Value(7),
		"name": types.StringValue("By host"), "team_id": types.StringNull(),
		"all_integrations": types.BoolValue(true), "integration_ids": types.ListValueMust(types.StringType, nil),
		"expression": types.StringValue("false"), "fields": types.ListValueMust(types.StringType, []attr.Value{types.StringValue(" zone/name "), types.StringValue("db.id")}),
		"include_service": types.BoolValue(false), "window_minutes": types.Int64Value(15),
		"enabled": types.BoolValue(false), "grouping_enabled": types.BoolValue(true), "grouping_priority": types.Int64Value(0), "grouping_max_minutes": types.Int64Value(60),
	}
}

func TestCorrelationRuleValidation(t *testing.T) {
	r := onpager.NewCorrelationRuleResource()
	s := configuredResource(t, r, func(w http.ResponseWriter, _ *http.Request) { t.Error("invalid input reached API"); w.WriteHeader(500) })
	for _, tc := range []struct {
		name     string
		changes  map[string]attr.Value
		deferred bool
	}{
		{"no key", map[string]attr.Value{"fields": types.ListNull(types.StringType)}, false},
		{"duplicates", map[string]attr.Value{"fields": types.ListValueMust(types.StringType, []attr.Value{types.StringValue("x"), types.StringValue("x")})}, false},
		{"service without team", map[string]attr.Value{"include_service": types.BoolValue(true)}, false},
		{"unknown team", map[string]attr.Value{"team_id": types.StringUnknown(), "include_service": types.BoolValue(true)}, true},
		{"unknown team with short cap", map[string]attr.Value{"team_id": types.StringUnknown(), "grouping_max_minutes": types.Int64Value(14)}, false},
		{"unknown team without key", map[string]attr.Value{"team_id": types.StringUnknown(), "fields": types.ListNull(types.StringType)}, false},
		{"unexpected integration reference", map[string]attr.Value{"integration_ids": types.ListValueMust(types.StringType, []attr.Value{types.StringUnknown()})}, false},
		{"service without team with pending source", map[string]attr.Value{"include_service": types.BoolValue(true), "all_integrations": types.BoolValue(false), "integration_ids": types.ListUnknown(types.StringType)}, false},
		{"no selected integrations", map[string]attr.Value{"all_integrations": types.BoolValue(false)}, false},
		{"unknown integration", map[string]attr.Value{"all_integrations": types.BoolValue(false), "integration_ids": types.ListValueMust(types.StringType, []attr.Value{types.StringUnknown()})}, true},
		{"null integration", map[string]attr.Value{"all_integrations": types.BoolValue(false), "integration_ids": types.ListValueMust(types.StringType, []attr.Value{types.StringNull()})}, false},
		{"short window cap", map[string]attr.Value{"grouping_max_minutes": types.Int64Value(14)}, false},
		{"disabled grouping", map[string]attr.Value{"grouping_enabled": types.BoolNull()}, false},
		{"unknown grouping", map[string]attr.Value{"grouping_enabled": types.BoolUnknown()}, true},
		{"long expression", map[string]attr.Value{"expression": types.StringValue(strings.Repeat("я", 2049))}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := correlationValues()
			for k, x := range tc.changes {
				v[k] = x
			}
			state := valueState(t, s, v)
			var validated resource.ValidateConfigResponse
			r.(resource.ResourceWithValidateConfig).ValidateConfig(t.Context(), resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: s, Raw: state.Raw}}, &validated)
			if validated.Diagnostics.HasError() == tc.deferred {
				t.Errorf("validation: %v", validated.Diagnostics)
			}
			created := resource.CreateResponse{State: tfsdk.State{Schema: s}}
			r.Create(t.Context(), resource.CreateRequest{Plan: tfsdk.Plan{Schema: s, Raw: state.Raw}}, &created)
			if !created.Diagnostics.HasError() {
				t.Error("unresolved or invalid declaration applied")
			}
		})
	}
}

func TestCorrelationRuleStrictImport(t *testing.T) {
	r := onpager.NewCorrelationRuleResource()
	s := configuredResource(t, r, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("import must defer API calls to refresh")
		w.WriteHeader(500)
	})
	for _, id := range []string{fTeam, "00000000-0000-0000-0000-000000000000", fTeam + "/" + fService, "global", "AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA"} {
		state := valueState(t, s, correlationValues())
		state.RemoveResource(t.Context())
		resp := resource.ImportStateResponse{State: state}
		r.(resource.ResourceWithImportState).ImportState(t.Context(), resource.ImportStateRequest{ID: id}, &resp)
		if resp.Diagnostics.HasError() == (id == fTeam) {
			t.Fatalf("import %q: %v", id, resp.Diagnostics)
		}
	}
}

func TestCorrelationRuleFailuresRetainState(t *testing.T) {
	for _, method := range []string{"GET", "PATCH", "DELETE"} {
		for _, tc := range []struct {
			status int
			body   string
		}{
			{401, `{"error":{"code":"unauthorized"}}`}, {403, `{"error":{"code":"forbidden"}}`},
			{404, `{"error":{"code":"forbidden"}}`}, {404, `{"error":{"code":"not_found"}}`},
			{412, `{"error":{"code":"revision_mismatch"}}`}, {422, `{"error":{"code":"invalid_request"}}`}, {500, ""},
		} {
			t.Run(fmt.Sprintf("%s%d", method, tc.status), func(t *testing.T) {
				calls := 0
				r := onpager.NewCorrelationRuleResource()
				s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
					calls++
					tag := `"7"`
					if method == "GET" {
						tag = ""
					}
					if q.Method != method || q.URL.RequestURI() != "/v1/correlation-rules/"+fTeam || q.Header.Get("If-Match") != tag {
						t.Errorf("unexpected request %s %s %q", q.Method, q.URL, q.Header.Get("If-Match"))
					}
					w.WriteHeader(tc.status)
					io.WriteString(w, tc.body)
				})
				state := valueState(t, s, correlationValues())
				var got tfsdk.State
				var failed bool
				switch method {
				case "GET":
					resp := resource.ReadResponse{State: state}
					r.Read(t.Context(), resource.ReadRequest{State: state}, &resp)
					got, failed = resp.State, resp.Diagnostics.HasError()
				case "PATCH":
					v := correlationValues()
					v["grouping_max_minutes"] = types.Int64Value(0)
					v["revision"] = types.Int64Unknown()
					plan := valueState(t, s, v)
					resp := resource.UpdateResponse{State: state}
					r.Update(t.Context(), resource.UpdateRequest{State: state, Plan: tfsdk.Plan{Schema: s, Raw: plan.Raw}}, &resp)
					got, failed = resp.State, resp.Diagnostics.HasError()
				case "DELETE":
					resp := resource.DeleteResponse{State: state}
					r.Delete(t.Context(), resource.DeleteRequest{State: state}, &resp)
					got, failed = resp.State, resp.Diagnostics.HasError()
				}
				absent := tc.status == 404 && strings.Contains(tc.body, "not_found") && method != "PATCH"
				if failed == absent || calls != 1 || failed && !got.Raw.Equal(state.Raw) || absent && method == "GET" && !got.Raw.IsNull() {
					t.Fatalf("failed=%v calls=%d, state unexpectedly removed or changed", failed, calls)
				}
			})
		}
	}
}

func TestCorrelationRulePartialWriteKeepsIdentityAndIntent(t *testing.T) {
	for _, create := range []bool{true, false} {
		r := onpager.NewCorrelationRuleResource()
		s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
			if create && q.Method == "POST" {
				w.Header().Set("ETag", `"1"`)
				w.WriteHeader(201)
				fmt.Fprintf(w, `{"id":%q,"revision":1}`, fTeam)
			} else if !create && q.Method == "PATCH" {
				w.Header().Set("ETag", `"8"`)
				fmt.Fprintf(w, `{"id":%q,"revision":8}`, fService)
			} else {
				t.Errorf("unexpected %s", q.Method)
				w.WriteHeader(500)
			}
		})
		v := correlationValues()
		v["name"] = types.StringValue("Intended")
		v["id"] = types.StringUnknown()
		v["revision"] = types.Int64Unknown()
		plan := tfsdk.Plan{Schema: s, Raw: valueState(t, s, v).Raw}
		v["id"] = types.StringValue(fTeam)
		if create {
			v["revision"] = types.Int64Value(1)
			resp := resource.CreateResponse{State: tfsdk.State{Schema: s}}
			r.Create(t.Context(), resource.CreateRequest{Plan: plan}, &resp)
			if !resp.Diagnostics.HasError() || !resp.State.Raw.Equal(valueState(t, s, v).Raw) {
				t.Fatalf("lost committed create identity: %v", resp.Diagnostics)
			}
		} else {
			v["revision"] = types.Int64Null()
			state := valueState(t, s, correlationValues())
			resp := resource.UpdateResponse{State: state}
			r.Update(t.Context(), resource.UpdateRequest{State: state, Plan: plan}, &resp)
			if !resp.Diagnostics.HasError() || !resp.State.Raw.Equal(valueState(t, s, v).Raw) {
				t.Fatalf("untrusted receipt replaced prior identity or failed to preserve intent: %v", resp.Diagnostics)
			}
		}
	}
}
