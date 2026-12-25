package provider_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	onpager "github.com/onpager/terraform-provider-onpager/internal/provider"
)

const agentSource = `{"model":"office/fast","default_agent":"oncall","agents":{"oncall":{"system":"{{ .Scenario }}"}},"providers":{"office":{"package":"@opencode/ai/providers/openai-compatible","env":["LLM_KEY"],"settings":{"baseURL":"https://model.example.invalid/v1"}}}}`

func agentProfileValues() map[string]attr.Value {
	return map[string]attr.Value{
		"id": types.StringValue(fService), "team_id": types.StringNull(), "revision": types.Int64Value(4),
		"opencode_json": types.StringValue(agentSource), "max_tokens": types.Int64Value(32000), "max_tools": types.Int64Value(15), "timeout_seconds": types.Int64Value(120),
		"grants": types.MapValueMust(types.SetType{ElemType: types.StringType}, map[string]attr.Value{
			"obs": types.SetValueMust(types.StringType, []attr.Value{types.StringValue("orders"), types.StringValue("logs")}),
		}),
		"secrets": types.MapNull(types.StringType), "secrets_version": types.Int64Value(1),
	}
}

func agentProfileConfig(t *testing.T, s schema.Schema, values map[string]attr.Value, secret bool) tfsdk.Config {
	t.Helper()
	v := valueState(t, s, values)
	if secret {
		d := v.SetAttribute(t.Context(), path.Root("secrets"), types.MapValueMust(types.StringType, map[string]attr.Value{"LLM_KEY": types.StringValue("fixture-private-key")}))
		if d.HasError() {
			t.Fatal(d)
		}
	}
	return tfsdk.Config{Schema: s, Raw: v.Raw}
}

func profileConfirmation(id string, rev int) string {
	return fmt.Sprintf(`{"id":%q,"enabled":true,"revision":%d,"model":"fast","tools":["obs.logs","obs.orders"]}`, id, rev)
}

func TestAgentProfileCreateUsesWriteOnlyConfigAndRetainsCommittedIdentity(t *testing.T) {
	for _, malformed := range []bool{false, true} {
		t.Run(fmt.Sprint(malformed), func(t *testing.T) {
			r := onpager.NewAgentProfileResource()
			calls := 0
			var id string
			s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
				calls++
				var in map[string]json.RawMessage
				if json.NewDecoder(q.Body).Decode(&in) != nil || string(in["revision"]) != "0" || string(in["secrets"]) != `{"LLM_KEY":"fixture-private-key"}` || in["secrets_version"] != nil || in["team_id"] != nil || string(in["grants"]) != `{"obs":["logs","orders"]}` {
					t.Error("unexpected create request or missing write-only config")
				}
				var got string
				if json.Unmarshal(in["id"], &got) != nil || len(got) != 36 || calls == 2 && got != id {
					t.Error("missing or changed generated UUID")
				}
				id = got
				if malformed && calls == 2 {
					fmt.Fprint(w, `{}`)
					return
				}
				fmt.Fprint(w, profileConfirmation(id, calls-1))
			})
			secrets := s.Attributes["secrets"].(schema.MapAttribute)
			if !secrets.WriteOnly || !secrets.Sensitive || secrets.Computed {
				t.Fatal("secret map must be sensitive and write-only")
			}
			values := agentProfileValues()
			values["id"] = types.StringUnknown()
			values["revision"] = types.Int64Unknown()
			planned := valueState(t, s, values)
			resp := resource.CreateResponse{State: tfsdk.State{Schema: s}}
			r.Create(t.Context(), resource.CreateRequest{Plan: tfsdk.Plan{Schema: s, Raw: planned.Raw}, Config: agentProfileConfig(t, s, values, true)}, &resp)
			if resp.Diagnostics.HasError() != malformed || calls != 2 || strings.Contains(resp.State.Raw.String(), "fixture-private-key") {
				t.Fatal("invalid committed state", resp.Diagnostics)
			}
			values["id"] = types.StringValue(id)
			values["revision"] = types.Int64Value(1)
			if malformed {
				values["revision"] = types.Int64Null()
			}
			if !resp.State.Raw.Equal(valueState(t, s, values).Raw) {
				t.Fatal("lost create identity, known intent or accepted unconfirmed revision")
			}
		})
	}
}

func TestAgentProfileUpdatesRequireExplicitCredentialRotation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		version  int64
		supply   bool
		calls    int
		rejected bool
	}{
		{"omitted credentials", 1, false, 2, false},
		{"unchanged version", 1, true, 2, false},
		{"rotation", 2, true, 2, false},
		{"missing key", 2, false, 0, true},
		{"new endpoint", 1, true, 0, true},
		{"stale save", 2, true, 2, true},
		{"equivalent JSON", 1, true, 0, false},
		{"scope change", 1, true, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := onpager.NewAgentProfileResource()
			calls := 0
			s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
				calls++
				var in map[string]json.RawMessage
				if json.NewDecoder(q.Body).Decode(&in) != nil || string(in["revision"]) != "4" || string(in["id"]) != `"`+fService+`"` || string(in["max_tokens"]) != "42000" {
					t.Error("update did not use complete plan and saved revision")
				}
				if (tc.version == 2) != (string(in["secrets"]) == `{"LLM_KEY":"fixture-private-key"}`) || tc.version == 1 && in["secrets"] != nil {
					t.Error("incorrect secret replay or omitted rotation")
				}
				if tc.name == "stale save" && calls == 2 {
					w.WriteHeader(409)
					fmt.Fprint(w, `{"error":{"code":"validation_failed","message":"fixture-private-key"}}`)
					return
				}
				fmt.Fprint(w, profileConfirmation(fService, 3+calls))
			})
			state := valueState(t, s, agentProfileValues())
			values := agentProfileValues()
			values["secrets_version"] = types.Int64Value(tc.version)
			values["revision"] = types.Int64Unknown()
			values["max_tokens"] = types.Int64Value(42000)
			switch tc.name {
			case "new endpoint":
				values["opencode_json"] = types.StringValue(strings.Replace(agentSource, "model.example", "other.example", 1))
			case "equivalent JSON":
				values["max_tokens"] = types.Int64Value(32000)
				values["opencode_json"] = types.StringValue("  " + agentSource + "\n")
			case "scope change":
				values["team_id"] = types.StringValue(fTeam)
			}
			planned := valueState(t, s, values)
			resp := resource.UpdateResponse{State: state}
			r.Update(t.Context(), resource.UpdateRequest{State: state, Plan: tfsdk.Plan{Schema: s, Raw: planned.Raw}, Config: agentProfileConfig(t, s, values, tc.supply)}, &resp)
			if resp.Diagnostics.HasError() != tc.rejected || calls != tc.calls || strings.Contains(fmt.Sprint(resp.Diagnostics, resp.State.Raw), "fixture-private-key") {
				t.Fatal("unexpected update or credential exposure", calls)
			}
			if tc.rejected {
				if !resp.State.Raw.Equal(state.Raw) {
					t.Error("rejected update changed state")
				}
				return
			}
			values["revision"] = types.Int64Value(4 + int64(calls/2))
			if !resp.State.Raw.Equal(valueState(t, s, values).Raw) {
				t.Fatal("update lost plan, version or acknowledged revision")
			}
		})
	}
}

func TestAgentProfileRefreshAndImportUseDirectDocument(t *testing.T) {
	for _, mode := range []string{"import", "refresh", "drift", "absent", "denied", "proxy 404", "foreign scope"} {
		t.Run(mode, func(t *testing.T) {
			r := onpager.NewAgentProfileResource()
			calls := 0
			document := strings.Replace(agentSource, `"model":"office/fast","default_agent":"oncall"`, `"default_agent": "oncall", "model": "office/fast"`, 1)
			s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
				calls++
				if q.Method != "GET" || q.URL.RequestURI() != "/v1/agent/profiles/"+fService {
					t.Error("refresh must directly read one document")
				}
				scope := ""
				switch mode {
				case "absent":
					w.WriteHeader(404)
					fmt.Fprint(w, `{"error":{"code":"not_found"}}`)
					return
				case "denied":
					w.WriteHeader(403)
					return
				case "proxy 404":
					w.WriteHeader(404)
					return
				case "drift":
					document = strings.Replace(document, "office/fast", "office/new", 1)
				case "foreign scope", "import":
					scope = fmt.Sprintf(`,"team_id":%q`, fTeam)
				}
				fmt.Fprintf(w, `{"id":%q,"document":%q,"revision":7,"max_tokens":32000,"max_tools":15,"timeout_seconds":120,"grants":{"obs":["logs","orders"]}%s}`, fService, document, scope)
			})
			values := agentProfileValues()
			values["max_tokens"] = types.Int64Value(0)
			state := valueState(t, s, values)
			if mode == "import" {
				imported := resource.ImportStateResponse{State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(t.Context()), nil)}}
				r.(resource.ResourceWithImportState).ImportState(t.Context(), resource.ImportStateRequest{ID: fService}, &imported)
				if imported.Diagnostics.HasError() || calls != 0 {
					t.Fatal("invalid UUID import", imported.Diagnostics)
				}
				state = imported.State
			}
			resp := resource.ReadResponse{State: state}
			r.Read(t.Context(), resource.ReadRequest{State: state}, &resp)
			if calls != 1 {
				t.Fatal("unexpected refresh request count")
			}
			switch mode {
			case "absent":
				if resp.Diagnostics.HasError() || !resp.State.Raw.IsNull() {
					t.Fatal("confirmed disabled/missing profile kept")
				}
			case "denied", "proxy 404", "foreign scope":
				if !resp.Diagnostics.HasError() || !resp.State.Raw.Equal(state.Raw) {
					t.Fatal("invalid response changed state")
				}
			default:
				values["revision"] = types.Int64Value(7)
				if mode == "import" || mode == "drift" {
					values["opencode_json"] = types.StringValue(document)
				}
				if mode == "import" {
					values["secrets_version"] = types.Int64Null()
					values["team_id"] = types.StringValue(fTeam)
					values["max_tokens"] = types.Int64Value(32000)
				}
				if resp.Diagnostics.HasError() || !resp.State.Raw.Equal(valueState(t, s, values).Raw) {
					t.Fatal("incorrect import, spelling, scope, grants or drift handling", resp.Diagnostics)
				}
			}
		})
	}
}

func TestAgentProfilePlanChecksCredentialDestinationAndVersion(t *testing.T) {
	r := onpager.NewAgentProfileResource()
	s := configuredResource(t, r, func(http.ResponseWriter, *http.Request) { t.Error("planning must never contact Control") })
	for name, tc := range map[string]struct {
		url     string
		version types.Int64
		supply  bool
		invalid bool
	}{
		"changed destination":    {"https://other.invalid/v1", types.Int64Value(1), true, true},
		"explicit rebind":        {"https://other.invalid/v1", types.Int64Value(2), true, false},
		"equivalent destination": {"https://MODEL.example.invalid:443/v1/", types.Int64Value(1), false, false},
		"missing version":        {"https://model.example.invalid/v1", types.Int64Null(), true, true},
		"missing secret":         {"https://model.example.invalid/v1", types.Int64Value(2), false, true},
		"unknown version":        {"https://other.invalid/v1", types.Int64Unknown(), true, false},
		"omitted version":        {"https://model.example.invalid/v1", types.Int64Null(), false, false},
	} {
		t.Run(name, func(t *testing.T) {
			prior := valueState(t, s, agentProfileValues())
			values := agentProfileValues()
			values["opencode_json"] = types.StringValue(strings.Replace(agentSource, "https://model.example.invalid/v1", tc.url, 1))
			values["secrets_version"] = tc.version
			config := agentProfileConfig(t, s, values, tc.supply)
			if tc.version.IsNull() {
				values["secrets_version"] = types.Int64Value(1)
			}
			plan := tfsdk.Plan{Schema: s, Raw: valueState(t, s, values).Raw}
			resp := resource.ModifyPlanResponse{Plan: plan}
			r.(resource.ResourceWithModifyPlan).ModifyPlan(t.Context(), resource.ModifyPlanRequest{State: prior, Plan: plan, Config: config}, &resp)
			if resp.Diagnostics.HasError() != tc.invalid || strings.Contains(fmt.Sprint(resp.Diagnostics), "fixture-private-key") {
				t.Fatal("incorrect credential validation")
			}
		})
	}
}

func TestAgentProfileDestroyUsesOnlySavedRevision(t *testing.T) {
	for _, status := range []int{200, 403, 409} {
		r := onpager.NewAgentProfileResource()
		calls := 0
		s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
			calls++
			var in map[string]int
			if q.Method != "POST" || q.URL.RequestURI() != "/v1/agent/profiles/"+fService+"/disable" || json.NewDecoder(q.Body).Decode(&in) != nil || len(in) != 1 || in["revision"] != 4 {
				t.Error("unsafe disable")
			}
			w.WriteHeader(status)
			fmt.Fprint(w, `{"revision":5}`)
		})
		state := valueState(t, s, agentProfileValues())
		resp := resource.DeleteResponse{State: state}
		r.Delete(t.Context(), resource.DeleteRequest{State: state}, &resp)
		if calls != 1 || resp.Diagnostics.HasError() != (status != 200) || status != 200 && !resp.State.Raw.Equal(state.Raw) {
			t.Error("unexpected disable, retry or state loss")
		}
	}
}

func TestAgentProfileValidationKeepsDocumentAndSecretsPrivate(t *testing.T) {
	r := onpager.NewAgentProfileResource()
	s := configuredResource(t, r, func(http.ResponseWriter, *http.Request) { t.Error("configuration validation must stay local") })
	if !s.Attributes["opencode_json"].(schema.StringAttribute).Sensitive {
		t.Error("the system prompt must be sensitive")
	}
	for name, invalid := range map[string]attr.Value{
		"inline URL credential": types.StringValue(strings.Replace(agentSource, "https://", "https://fixture-private-key@", 1)),
		"repeated JSON key":     types.StringValue(strings.Replace(agentSource, `"model":`, `"model":"fixture-private-key","model":`, 1)),
		"invalid JSON":          types.StringValue(`{"fixture-private-key":`),
	} {
		t.Run(name, func(t *testing.T) {
			values := agentProfileValues()
			values["opencode_json"] = invalid
			var resp resource.ValidateConfigResponse
			r.(resource.ResourceWithValidateConfig).ValidateConfig(t.Context(), resource.ValidateConfigRequest{Config: agentProfileConfig(t, s, values, true)}, &resp)
			if !resp.Diagnostics.HasError() || strings.Contains(fmt.Sprint(resp.Diagnostics), "fixture-private-key") {
				t.Fatal("invalid source accepted or exposed")
			}
		})
	}
}

func TestAgentProfileUpdateRequiresSavedIdentityAndRevision(t *testing.T) {
	r := onpager.NewAgentProfileResource()
	s := configuredResource(t, r, func(http.ResponseWriter, *http.Request) { t.Error("an update must never fall back to creation") })
	for key, field := range map[string]attr.Value{"id": types.StringNull(), "revision": types.Int64Null()} {
		prior := agentProfileValues()
		prior[key] = field
		state := valueState(t, s, prior)
		values := agentProfileValues()
		values["max_tokens"] = types.Int64Value(50000)
		values["secrets_version"] = types.Int64Value(2)
		plan := valueState(t, s, values)
		resp := resource.UpdateResponse{State: state}
		r.Update(t.Context(), resource.UpdateRequest{State: state, Plan: tfsdk.Plan{Schema: s, Raw: plan.Raw}, Config: agentProfileConfig(t, s, values, true)}, &resp)
		if !resp.Diagnostics.HasError() || !resp.State.Raw.Equal(state.Raw) {
			t.Error("missing identity or revision was usable for an update")
		}
	}
}
