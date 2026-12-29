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

const scenarioID = "33333333-3333-4333-8333-333333333333"
const scenarioPair = fTeam + "/" + scenarioID
const scenarioInstruction = `{"id":"` + scenarioID + `","profile_enabled":true,"revision":7,"customizable":true,"override_revision":3,"inherited":false,"prompt":"Team prompt."}`
const scenarioInherited = `{"id":"` + scenarioID + `","profile_enabled":true,"revision":7,"customizable":true,"override_revision":3,"inherited":true}`

func sharedScenarioValues() map[string]attr.Value {
	return map[string]attr.Value{
		"id": types.StringValue(scenarioID), "revision": types.Int64Value(7),
		"name": types.StringValue("db"), "enabled": types.BoolValue(true),
		"customizable": types.BoolValue(true), "chat_mode": types.StringValue("off"),
		"profiles": types.SetValueMust(types.StringType, []attr.Value{types.StringValue(fService)}),
		"prompt":   types.StringValue("Shared prompt."),
	}
}

func teamScenarioValues() map[string]attr.Value {
	return map[string]attr.Value{
		"id": types.StringValue(scenarioPair), "team_id": types.StringValue(fTeam), "scenario_id": types.StringValue(scenarioID),
		"profile_enabled": types.BoolValue(true), "revision": types.Int64Value(7), "override_revision": types.Int64Value(3), "prompt": types.StringValue("Team prompt."),
	}
}

func scenarioPlan(t *testing.T, s schema.Schema, values map[string]attr.Value) tfsdk.Plan {
	t.Helper()
	return tfsdk.Plan{Schema: s, Raw: valueState(t, s, values).Raw}
}

func TestAgentScenarioCreateSavesGeneratedIDAndValidatesReceipt(t *testing.T) {
	for _, valid := range []bool{true, false} {
		t.Run(fmt.Sprint(valid), func(t *testing.T) {
			r := onpager.NewAgentScenarioResource()
			var id string
			s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
				var b map[string]json.RawMessage
				_ = json.NewDecoder(q.Body).Decode(&b)
				id = strings.TrimPrefix(q.URL.Path, "/v1/agent/scenarios/")
				if q.Method != "PUT" || len(id) != 36 || string(b["revision"]) != "0" || string(b["protect_overrides"]) != "true" || string(b["profiles"]) != `["`+fService+`"]` {
					t.Error("create lost identity, profile binding, protection or revision")
				}
				if valid {
					fmt.Fprint(w, `{"revision":1}`)
				} else {
					fmt.Fprint(w, `{"revision":9}`)
				}
			})
			if !s.Attributes["prompt"].(schema.StringAttribute).Sensitive {
				t.Fatal("unprotected prompt")
			}
			v := sharedScenarioValues()
			v["id"], v["revision"] = types.StringUnknown(), types.Int64Unknown()
			resp := resource.CreateResponse{State: tfsdk.State{Schema: s}}
			r.Create(t.Context(), resource.CreateRequest{Plan: scenarioPlan(t, s, v)}, &resp)
			v["id"], v["revision"] = types.StringValue(id), types.Int64Null()
			if valid {
				v["revision"] = types.Int64Value(1)
			}
			if resp.Diagnostics.HasError() == valid || !resp.State.Raw.Equal(valueState(t, s, v).Raw) {
				t.Fatalf("committed create lost identity or trusted a foreign revision: %v", resp.Diagnostics)
			}
		})
	}
}

func TestAgentScenarioSharedUpdateAndDisableProtectTeamPrompts(t *testing.T) {
	for _, op := range []string{"update", "destroy"} {
		for _, status := range []int{200, 409, 403} {
			t.Run(fmt.Sprint(op, status), func(t *testing.T) {
				r := onpager.NewAgentScenarioResource()
				calls := 0
				s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
					calls++
					var b map[string]json.RawMessage
					_ = json.NewDecoder(q.Body).Decode(&b)
					if q.Method != "PUT" || q.URL.Path != "/v1/agent/scenarios/"+scenarioID || string(b["protect_overrides"]) != "true" || string(b["revision"]) != "7" {
						t.Error("unprotected or rebased write")
					}
					if op == "destroy" {
						if string(b["enabled"]) != "false" || string(b["profiles"]) != "[]" || string(b["prompt"]) != `"Shared prompt."` || string(b["customizable"]) != "true" {
							t.Error("destroy must publish a disabled scenario without bindings, preserving other fields")
						}
					} else if string(b["name"]) != `"changed"` {
						t.Error("update lost desired configuration")
					}
					w.WriteHeader(status)
					if status == 409 {
						fmt.Fprint(w, `{"error":{"code":"agent_scenario_overrides_present","message":"private"}}`)
					} else {
						fmt.Fprint(w, `{"revision":8}`)
					}
				})
				v := sharedScenarioValues()
				before := valueState(t, s, v)
				var message string
				var failed bool
				if op == "update" {
					v["name"], v["revision"] = types.StringValue("changed"), types.Int64Unknown()
					resp := resource.UpdateResponse{State: before}
					r.Update(t.Context(), resource.UpdateRequest{State: before, Plan: scenarioPlan(t, s, v)}, &resp)
					message, failed = fmt.Sprint(resp.Diagnostics), resp.Diagnostics.HasError()
					v["revision"] = types.Int64Value(8)
					if status == 200 && !resp.State.Raw.Equal(valueState(t, s, v).Raw) || status != 200 && !resp.State.Raw.Equal(before.Raw) {
						t.Error("wrong state after update")
					}
				} else {
					resp := resource.DeleteResponse{State: before}
					r.Delete(t.Context(), resource.DeleteRequest{State: before}, &resp)
					message, failed = fmt.Sprint(resp.Diagnostics), resp.Diagnostics.HasError()
					if status != 200 && !resp.State.Raw.Equal(before.Raw) {
						t.Error("failed destroy erased state")
					}
				}
				if calls != 1 || failed != (status != 200) || strings.Contains(message, "private") || status == 409 && !strings.Contains(message, "inheritance") {
					t.Fatal("expected one protected write, actionable diagnostic on conflict", calls, message)
				}
			})
		}
	}
}

func TestTeamAgentScenarioOverrideGuardAndCAS(t *testing.T) {
	for _, tc := range []struct {
		name, item string
		writes     int
		wantError  bool
	}{
		{"existing", scenarioInstruction, 0, true},
		{"not visible", "", 0, true},
		{"profile disabled", strings.Replace(scenarioInherited, `"profile_enabled":true`, `"profile_enabled":false`, 1), 0, true},
		{"customization disabled", strings.Replace(scenarioInherited, `"customizable":true`, `"customizable":false`, 1), 0, true},
		{"after reset", scenarioInherited, 1, false},
		{"concurrent change", scenarioInherited, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := onpager.NewTeamAgentScenarioOverrideResource()
			reads, writes := 0, 0
			s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
				if q.Method == "GET" {
					reads++
					if q.URL.RequestURI() != "/v1/teams/"+fTeam+"/agent/scenarios/"+scenarioID {
						t.Error("expected direct team instruction read")
					}
					fmt.Fprint(w, tc.item)
					return
				}
				writes++
				var b map[string]json.RawMessage
				_ = json.NewDecoder(q.Body).Decode(&b)
				if reads != 1 || q.Method != "PUT" || q.URL.Path != "/v1/teams/"+fTeam+"/agent/scenarios/"+scenarioID || string(b["revision"]) != "7" || string(b["override_revision"]) != "3" || string(b["prompt"]) != `"Team prompt."` {
					t.Error("ownership guard or dual CAS lost")
				}
				if tc.wantError {
					w.WriteHeader(409)
					return
				}
				fmt.Fprint(w, `{"revision":4}`)
			})
			if !s.Attributes["prompt"].(schema.StringAttribute).Sensitive {
				t.Fatal("unprotected team prompt")
			}
			v := teamScenarioValues()
			v["profile_enabled"] = types.BoolUnknown()
			v["id"], v["revision"], v["override_revision"] = types.StringUnknown(), types.Int64Unknown(), types.Int64Unknown()
			resp := resource.CreateResponse{State: tfsdk.State{Schema: s}}
			r.Create(t.Context(), resource.CreateRequest{Plan: scenarioPlan(t, s, v)}, &resp)
			if reads != 1 || writes != tc.writes || resp.Diagnostics.HasError() != tc.wantError || resp.State.Raw.IsNull() != tc.wantError || tc.name == "existing" && !strings.Contains(fmt.Sprint(resp.Diagnostics), "import") {
				t.Fatal(reads, writes, resp.Diagnostics)
			}
			if !tc.wantError {
				v = teamScenarioValues()
				v["override_revision"] = types.Int64Value(4)
				if !resp.State.Raw.Equal(valueState(t, s, v).Raw) {
					t.Fatal("creation replaced the shared revision with the override receipt")
				}
			}
		})
	}
}

func TestTeamAgentScenarioOverrideUpdateAndResetUseSavedRevisions(t *testing.T) {
	for _, op := range []string{"update", "reset"} {
		for _, status := range []int{200, 403, 404, 409} {
			t.Run(fmt.Sprint(op, status), func(t *testing.T) {
				r := onpager.NewTeamAgentScenarioOverrideResource()
				calls := 0
				s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
					calls++
					var b map[string]json.RawMessage
					_ = json.NewDecoder(q.Body).Decode(&b)
					want := `"Changed."`
					if op == "reset" {
						want = `""`
					}
					if q.Method != "PUT" || string(b["revision"]) != "7" || string(b["override_revision"]) != "3" || string(b["prompt"]) != want {
						t.Error("team preconditions or prompt lost")
					}
					w.WriteHeader(status)
					fmt.Fprint(w, `{"revision":4}`)
				})
				v := teamScenarioValues()
				before := valueState(t, s, v)
				if op == "update" {
					v["prompt"], v["revision"], v["override_revision"] = types.StringValue("Changed."), types.Int64Unknown(), types.Int64Unknown()
					resp := resource.UpdateResponse{State: before}
					r.Update(t.Context(), resource.UpdateRequest{State: before, Plan: scenarioPlan(t, s, v)}, &resp)
					v["revision"], v["override_revision"] = types.Int64Value(7), types.Int64Value(4)
					if resp.Diagnostics.HasError() != (status != 200) || status != 200 && !resp.State.Raw.Equal(before.Raw) || status == 200 && !resp.State.Raw.Equal(valueState(t, s, v).Raw) {
						t.Fatal("incorrect team update state", resp.Diagnostics)
					}
				} else {
					resp := resource.DeleteResponse{State: before}
					r.Delete(t.Context(), resource.DeleteRequest{State: before}, &resp)
					if resp.Diagnostics.HasError() != (status != 200) || status != 200 && !resp.State.Raw.Equal(before.Raw) {
						t.Fatal("incorrect team reset result", resp.Diagnostics)
					}
				}
				if calls != 1 {
					t.Fatal("retry or rebase", calls)
				}
			})
		}
	}
}

func TestAgentScenarioReadAndImport(t *testing.T) {
	for _, tc := range []struct {
		name, item            string
		status                int
		team, absent, invalid bool
	}{
		{"shared", `{"id":"` + scenarioID + `","name":"db","chat_mode":"off","revision":7,"enabled":true,"customizable":true,"profiles":["` + fService + `"],"prompt":"Shared prompt."}`, 200, false, false, false},
		{"missing shared", "", 200, false, true, false},
		{"shared forbidden", "", 403, false, false, true},
		{"team", scenarioInstruction, 200, true, false, false},
		{"disabled profile", strings.Replace(scenarioInstruction, `"profile_enabled":true`, `"profile_enabled":false`, 1), 200, true, false, false},
		{"inherited", scenarioInherited, 200, true, true, false},
		{"hidden", "", 200, true, false, true},
		{"team forbidden", "", 403, true, false, true},
		{"team not found", "", 404, true, false, true},
		{"incomplete", `{"id":"` + scenarioID + `","inherited":true}`, 200, true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, id, v := onpager.NewAgentScenarioResource(), scenarioID, sharedScenarioValues()
			if tc.team {
				r, id, v = onpager.NewTeamAgentScenarioOverrideResource(), scenarioPair, teamScenarioValues()
				if tc.name == "disabled profile" {
					v["profile_enabled"] = types.BoolValue(false)
				}
			}
			calls := 0
			s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
				calls++
				if tc.team {
					if q.Method != "GET" || q.URL.RequestURI() != "/v1/teams/"+fTeam+"/agent/scenarios/"+scenarioID {
						t.Error("expected direct team instruction read")
					}
					w.WriteHeader(tc.status)
					fmt.Fprint(w, tc.item)
					return
				}
				if q.Method != "GET" || !strings.Contains(q.URL.Query().Get("filter"), scenarioID) {
					t.Error("unexpected request during read")
				}
				w.WriteHeader(tc.status)
				fmt.Fprintf(w, `{"items":[%s],"has_more":false}`, tc.item)
			})
			imp := resource.ImportStateResponse{State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(t.Context()), nil)}}
			r.(resource.ResourceWithImportState).ImportState(t.Context(), resource.ImportStateRequest{ID: id}, &imp)
			if imp.Diagnostics.HasError() || calls != 0 {
				t.Fatal(imp.Diagnostics)
			}
			before := imp.State
			if tc.invalid || tc.absent {
				before = valueState(t, s, v)
			}
			resp := resource.ReadResponse{State: before}
			r.Read(t.Context(), resource.ReadRequest{State: before}, &resp)
			if calls != 1 || resp.Diagnostics.HasError() != tc.invalid || resp.State.Raw.IsNull() != tc.absent || !tc.absent && !resp.State.Raw.Equal(valueState(t, s, v).Raw) {
				t.Fatal("incorrect read or lost state", resp.Diagnostics)
			}
		})
	}
}

func TestAgentScenarioValidation(t *testing.T) {
	r := onpager.NewAgentScenarioResource()
	s := configuredResource(t, r, func(http.ResponseWriter, *http.Request) { t.Error("configuration validation reached Control") })
	for _, tc := range []struct {
		field   string
		value   attr.Value
		invalid bool
	}{
		{"name", types.StringValue("Bad name"), true},
		{"prompt", types.StringValue(" \n"), true},
		{"prompt", types.StringValue(strings.Repeat("ё", 4096)), false},
		{"prompt", types.StringValue(strings.Repeat("ё", 4097)), true},
		{"profiles", types.SetValueMust(types.StringType, nil), true},
		{"profiles", types.SetValueMust(types.StringType, []attr.Value{types.StringNull()}), true},
		{"profiles", types.SetValueMust(types.StringType, []attr.Value{types.StringUnknown()}), false},
		{"profiles", types.SetValueMust(types.StringType, []attr.Value{types.StringValue("invalid")}), true},
	} {
		v := sharedScenarioValues()
		v[tc.field] = tc.value
		resp := resource.ValidateConfigResponse{}
		r.(resource.ResourceWithValidateConfig).ValidateConfig(t.Context(), resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: s, Raw: valueState(t, s, v).Raw}}, &resp)
		if resp.Diagnostics.HasError() != tc.invalid {
			t.Error(tc.field, resp.Diagnostics)
		}
	}
	team := onpager.NewTeamAgentScenarioOverrideResource()
	s = configuredResource(t, team, func(http.ResponseWriter, *http.Request) { t.Error("invalid team prompt reached API") })
	v := teamScenarioValues()
	v["prompt"] = types.StringValue("")
	resp := resource.UpdateResponse{State: valueState(t, s, teamScenarioValues())}
	team.Update(t.Context(), resource.UpdateRequest{State: resp.State, Plan: scenarioPlan(t, s, v)}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("empty prompt performed implicit reset")
	}
	for _, id := range []string{scenarioID, scenarioPair + "/extra", fTeam + "/bad"} {
		imp := resource.ImportStateResponse{State: tfsdk.State{Schema: s}}
		team.(resource.ResourceWithImportState).ImportState(t.Context(), resource.ImportStateRequest{ID: id}, &imp)
		if !imp.Diagnostics.HasError() {
			t.Fatal("invalid import accepted", id)
		}
	}
	var saved types.String
	resp.State.GetAttribute(t.Context(), path.Root("prompt"), &saved)
	if saved.ValueString() != "Team prompt." {
		t.Fatal("invalid update changed prompt")
	}
}

func TestTeamAgentScenarioOverrideReconcilesUncertainReset(t *testing.T) {
	confirmed := strings.Replace(scenarioInherited, `"override_revision":3`, `"override_revision":4`, 1)
	for _, tc := range []struct {
		name, body string
		ok         bool
	}{
		{"reset", confirmed, true},
		{"new binding", strings.Replace(confirmed, `"revision":7`, `"revision":8`, 1), false},
		{"old revision", scenarioInherited, false},
		{"still explicit", scenarioInstruction, false},
		{"failed read", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := onpager.NewTeamAgentScenarioOverrideResource()
			calls := 0
			s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
				calls++
				if q.URL.RequestURI() != "/v1/teams/"+fTeam+"/agent/scenarios/"+scenarioID {
					t.Error("wrong route")
				}
				if calls == 1 && q.Method == "PUT" {
					panic(http.ErrAbortHandler)
				}
				if calls != 2 || q.Method != "GET" {
					t.Error("expected one read and no replay")
				}
				if tc.body == "" {
					w.WriteHeader(403)
					return
				}
				fmt.Fprint(w, tc.body)
			})
			before := valueState(t, s, teamScenarioValues())
			resp := resource.DeleteResponse{State: before}
			r.Delete(t.Context(), resource.DeleteRequest{State: before}, &resp)
			if calls != 2 || resp.Diagnostics.HasError() == tc.ok || !tc.ok && !resp.State.Raw.Equal(before.Raw) {
				t.Error("unexpected reconciliation", calls, resp.Diagnostics)
			}
		})
	}
}
