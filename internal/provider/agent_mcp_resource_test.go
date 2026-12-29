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

const mcpURL = "https://obs.invalid/mcp"

func agentMCPValues() map[string]attr.Value {
	toolType := types.ObjectType{AttrTypes: map[string]attr.Type{"name": types.StringType, "description": types.StringType, "fixed_json": types.StringType}}
	tool := func(name, fixed string) attr.Value {
		return types.ObjectValueMust(toolType.AttrTypes, map[string]attr.Value{
			"name": types.StringValue(name), "description": types.StringValue("Read " + name), "fixed_json": types.StringValue(fixed),
		})
	}
	return map[string]attr.Value{
		"id": types.StringValue(fTeam), "name": types.StringValue("obs"), "url": types.StringValue(mcpURL), "revision": types.Int64Value(7),
		"enabled": types.BoolValue(true), "token": types.StringNull(), "token_version": types.Int64Value(1), "has_token": types.BoolValue(true),
		"tools": types.ListValueMust(toolType, []attr.Value{tool("logs", `{ "z": 9007199254740992, "a": true }`), tool("calls", "{}")}),
	}
}

func TestAgentMCPServerCreateUsesConfigToken(t *testing.T) {
	for _, malformed := range []bool{false, true} {
		r := onpager.NewAgentMCPServerResource()
		var assigned string
		s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
			assigned = strings.TrimPrefix(q.URL.Path, "/v1/agent/mcp-servers/")
			var in map[string]json.RawMessage
			if q.Method != "PUT" || len(assigned) != 36 || assigned == fTeam || json.NewDecoder(q.Body).Decode(&in) != nil ||
				string(in["revision"]) != "0" || string(in["token"]) != `"fixture-token"` ||
				!strings.Contains(string(in["tools"]), `"fixed":{"z":9007199254740992,"a":true}`) || len(in) != 6 {
				t.Error("create must use a fresh UUID, write-only token and complete unmodified tools")
			}
			if malformed {
				fmt.Fprint(w, `{}`)
				return
			}
			fmt.Fprint(w, `{"revision":1}`)
		})
		tokenAttr := s.Attributes["token"].(schema.StringAttribute)
		if !tokenAttr.WriteOnly || !tokenAttr.Sensitive {
			t.Fatal("token must be sensitive and write-only")
		}
		values := agentMCPValues()
		values["id"], values["revision"], values["has_token"] = types.StringUnknown(), types.Int64Unknown(), types.BoolUnknown()
		plan := valueState(t, s, values)
		values["token"] = types.StringValue("fixture-token")
		cfg := valueState(t, s, values)
		resp := resource.CreateResponse{State: tfsdk.State{Schema: s}}
		r.Create(t.Context(), resource.CreateRequest{Plan: tfsdk.Plan{Schema: s, Raw: plan.Raw}, Config: tfsdk.Config{Schema: s, Raw: cfg.Raw}}, &resp)
		want := agentMCPValues()
		want["id"], want["revision"] = types.StringValue(assigned), types.Int64Value(1)
		if malformed {
			want["revision"] = types.Int64Null()
		}
		if resp.Diagnostics.HasError() != malformed || !resp.State.Raw.Equal(valueState(t, s, want).Raw) {
			t.Fatal("lost committed state, wrong revision or stored write-only token", resp.Diagnostics)
		}
	}
}

func TestAgentMCPServerUpdateCredentialBinding(t *testing.T) {
	const other = "https://other.invalid/mcp"
	for _, tc := range []struct {
		name, url string
		version   types.Int64
		token     types.String
		wire      string
		rejected  bool
	}{
		{"same version", mcpURL, types.Int64Value(1), types.StringValue("old"), "", false},
		{"both omitted", mcpURL, types.Int64Null(), types.StringNull(), "", false},
		{"equivalent URL", "https://OBS.invalid:443/mcp/", types.Int64Value(1), types.StringNull(), "", false},
		{"rotate", other, types.Int64Value(2), types.StringValue("replacement"), `"replacement"`, false},
		{"clear", other, types.Int64Value(2), types.StringValue(""), `""`, false},
		{"no replay on URL change", other, types.Int64Value(1), types.StringValue("old"), "", true},
		{"missing replacement", other, types.Int64Value(2), types.StringNull(), "", true},
		{"missing version", mcpURL, types.Int64Null(), types.StringValue("new"), "", true},
		{"invalid version", mcpURL, types.Int64Value(0), types.StringValue("new"), "", true},
		{"unknown token", other, types.Int64Value(2), types.StringUnknown(), "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := onpager.NewAgentMCPServerResource()
			calls := 0
			s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
				calls++
				var in map[string]json.RawMessage
				if q.Method != "PUT" || q.URL.RequestURI() != "/v1/agent/mcp-servers/"+fTeam || json.NewDecoder(q.Body).Decode(&in) != nil ||
					string(in["revision"]) != "7" || string(in["enabled"]) != "false" || string(in["token"]) != tc.wire {
					t.Error("wrong credential action or revision")
				}
				fmt.Fprint(w, `{"revision":8}`)
			})
			state := valueState(t, s, agentMCPValues())
			values := agentMCPValues()
			values["url"], values["enabled"] = types.StringValue(tc.url), types.BoolValue(false)
			values["revision"], values["has_token"] = types.Int64Unknown(), types.BoolUnknown()
			if !tc.version.IsNull() {
				values["token_version"] = tc.version
			}
			plan := valueState(t, s, values)
			values["token"], values["token_version"] = tc.token, tc.version
			config := valueState(t, s, values)
			req := resource.UpdateRequest{State: state, Plan: tfsdk.Plan{Schema: s, Raw: plan.Raw}, Config: tfsdk.Config{Schema: s, Raw: config.Raw}}
			resp := resource.UpdateResponse{State: state}
			r.Update(t.Context(), req, &resp)
			if tc.rejected {
				if calls != 0 || !resp.Diagnostics.HasError() || !resp.State.Raw.Equal(state.Raw) {
					t.Fatal("unsafe credential action was not rejected before writing")
				}
				return
			}
			values["revision"], values["token"], values["has_token"] = types.Int64Value(8), types.StringNull(), types.BoolValue(tc.wire != `""`)
			if tc.version.IsNull() {
				values["token_version"] = types.Int64Value(1)
			}
			if calls != 1 || resp.Diagnostics.HasError() || !resp.State.Raw.Equal(valueState(t, s, values).Raw) {
				t.Fatal("unexpected saved token presence, secret or revision", resp.Diagnostics)
			}
		})
	}
}

const agentMCPPage = `{"items":[{"id":"` + fTeam + `","name":"obs","url":"https://obs.invalid/mcp","revision":7,"enabled":false,"has_token":true,"tools":[{"name":"logs","description":"Read logs","fixed":{"a":true,"z":9007199254740992}},{"name":"calls","description":"Read calls"}]}],"has_more":false}`

func TestAgentMCPServerRefreshAndImport(t *testing.T) {
	r := onpager.NewAgentMCPServerResource()
	s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
		if q.Method != "GET" || q.URL.Path != "/v1/agent/mcp-servers" {
			t.Error("read/import attempted a mutation or discovery")
		}
		fmt.Fprint(w, agentMCPPage)
	})
	values := agentMCPValues()
	values["url"] = types.StringValue("https://OBS.invalid:443/mcp/")
	state := valueState(t, s, values)
	read := resource.ReadResponse{State: state}
	r.Read(t.Context(), resource.ReadRequest{State: state}, &read)
	values["enabled"] = types.BoolValue(false)
	if read.Diagnostics.HasError() || !read.State.Raw.Equal(valueState(t, s, values).Raw) {
		t.Fatal("disabled status, JSON or equivalent URL spelling lost", read.Diagnostics)
	}
	imported := resource.ImportStateResponse{State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(t.Context()), nil)}}
	r.(resource.ResourceWithImportState).ImportState(t.Context(), resource.ImportStateRequest{ID: fTeam}, &imported)
	if imported.Diagnostics.HasError() {
		t.Fatal(imported.Diagnostics)
	}
	refresh := resource.ReadResponse{State: imported.State}
	r.Read(t.Context(), resource.ReadRequest{State: imported.State}, &refresh)
	var version types.Int64
	var token, url types.String
	var hasToken types.Bool
	refresh.Diagnostics.Append(refresh.State.GetAttribute(t.Context(), path.Root("token"), &token)...)
	refresh.Diagnostics.Append(refresh.State.GetAttribute(t.Context(), path.Root("token_version"), &version)...)
	refresh.Diagnostics.Append(refresh.State.GetAttribute(t.Context(), path.Root("has_token"), &hasToken)...)
	refresh.Diagnostics.Append(refresh.State.GetAttribute(t.Context(), path.Root("url"), &url)...)
	if refresh.Diagnostics.HasError() || !version.IsNull() || !token.IsNull() || !hasToken.ValueBool() || url.ValueString() != mcpURL {
		t.Fatal("import invented a credential or version", refresh.Diagnostics)
	}
}

func TestAgentMCPServerDestroyUsesSavedRevisionAndClearsToken(t *testing.T) {
	for _, status := range []int{200, 403, 404, 409} {
		r := onpager.NewAgentMCPServerResource()
		calls := 0
		s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
			calls++
			var in map[string]json.RawMessage
			if q.Method != "PUT" || q.URL.RequestURI() != "/v1/agent/mcp-servers/"+fTeam || json.NewDecoder(q.Body).Decode(&in) != nil ||
				string(in["revision"]) != "7" || string(in["enabled"]) != "false" || string(in["token"]) != `""` || !strings.Contains(string(in["tools"]), `"calls"`) {
				t.Error("destroy must publish the disabled definition with token cleared")
			}
			w.WriteHeader(status)
			fmt.Fprint(w, `{"revision":8}`)
		})
		v := agentMCPValues()
		v["enabled"] = types.BoolValue(false)
		state := valueState(t, s, v)
		resp := resource.DeleteResponse{State: state}
		r.Delete(t.Context(), resource.DeleteRequest{State: state}, &resp)
		if calls != 1 || resp.Diagnostics.HasError() != (status != 200) || status != 200 && !resp.State.Raw.Equal(state.Raw) {
			t.Fatal("unexpected replay or state loss on retirement")
		}
	}
}

func TestAgentMCPServerPlanningProtectsSavedCredentials(t *testing.T) {
	r := onpager.NewAgentMCPServerResource()
	s := configuredResource(t, r, func(http.ResponseWriter, *http.Request) { t.Error("plan must not make requests") })
	state := valueState(t, s, agentMCPValues())
	for name, tc := range map[string]struct {
		version types.Int64
		token   types.String
		fail    bool
	}{
		"same version":  {types.Int64Value(1), types.StringValue("ignored"), true},
		"missing token": {types.Int64Value(2), types.StringNull(), true},
		"clear":         {types.Int64Value(2), types.StringValue(""), false},
		"unknown":       {types.Int64Unknown(), types.StringUnknown(), false},
	} {
		t.Run(name, func(t *testing.T) {
			values := agentMCPValues()
			values["url"], values["token_version"] = types.StringValue("https://new.invalid/mcp"), tc.version
			p := valueState(t, s, values)
			values["token"] = tc.token
			cfg := valueState(t, s, values)
			plan := tfsdk.Plan{Schema: s, Raw: p.Raw}
			res := resource.ModifyPlanResponse{Plan: plan}
			r.(resource.ResourceWithModifyPlan).ModifyPlan(t.Context(), resource.ModifyPlanRequest{State: state, Plan: plan, Config: tfsdk.Config{Schema: s, Raw: cfg.Raw}}, &res)
			if res.Diagnostics.HasError() != tc.fail {
				t.Fatal("unsafe change accepted or safe change rejected", res.Diagnostics)
			}
		})
	}
}

func TestAgentMCPServerReadOnlyConfirmedAbsenceRemovesState(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
		absent bool
	}{
		"missing":    {200, `{"items":[],"has_more":false}`, true},
		"route 404":  {404, `{"error":{"code":"not_found"}}`, false},
		"forbidden":  {403, `{"error":{"code":"forbidden"}}`, false},
		"wrong name": {200, strings.Replace(agentMCPPage, `"obs"`, `"other"`, 1), false},
		"incomplete": {200, `{"items":[]}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := onpager.NewAgentMCPServerResource()
			s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) { w.WriteHeader(tc.status); fmt.Fprint(w, tc.body) })
			state := valueState(t, s, agentMCPValues())
			resp := resource.ReadResponse{State: state}
			r.Read(t.Context(), resource.ReadRequest{State: state}, &resp)
			if resp.State.Raw.IsNull() != tc.absent || resp.Diagnostics.HasError() == tc.absent || !tc.absent && !resp.State.Raw.Equal(state.Raw) {
				t.Fatal("incorrect absence or unsafe state update")
			}
		})
	}
}

func TestAgentMCPServerConfigAllowsExactArgumentsWithUnknownToken(t *testing.T) {
	r := onpager.NewAgentMCPServerResource()
	s := configuredResource(t, r, func(http.ResponseWriter, *http.Request) { t.Error("validation made a request") })
	v := agentMCPValues()
	v["token"] = types.StringUnknown()
	cfg := valueState(t, s, v)
	if d := cfg.SetAttribute(t.Context(), path.Root("tools").AtListIndex(0).AtName("fixed_json"), types.StringValue(`{"filters":[{"source_id":9007199254740993}]}`)); d.HasError() {
		t.Fatal(d)
	}
	var result resource.ValidateConfigResponse
	r.(resource.ResourceWithValidateConfig).ValidateConfig(t.Context(), resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: s, Raw: cfg.Raw}}, &result)
	if result.Diagnostics.HasError() {
		t.Fatal("valid precise number rejected", result.Diagnostics)
	}
}

func TestAgentMCPServerRefreshAndDestroyPreserveExactNumbers(t *testing.T) {
	for name, tc := range map[string]struct {
		prior, observed, want string
	}{
		"equivalent":      {`{"n":[1.0,1e1]}`, `{"n":[1,10]}`, `{"n":[1.0,1e1]}`},
		"new exact value": {`{"n":9007199254740992}`, `{"n":9007199254740993}`, `{"n":9007199254740993}`},
	} {
		t.Run(name, func(t *testing.T) {
			r := onpager.NewAgentMCPServerResource()
			writes := 0
			s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
				if q.Method != "GET" {
					writes++
					var request struct {
						Tools []struct {
							Fixed json.RawMessage `json:"fixed"`
						} `json:"tools"`
						Enabled *bool `json:"enabled"`
					}
					if q.Method != "PUT" || json.NewDecoder(q.Body).Decode(&request) != nil || request.Enabled == nil || *request.Enabled || len(request.Tools) == 0 || string(request.Tools[0].Fixed) != tc.want {
						t.Error("destroy must disable the server and preserve its exact JSON numbers")
					}
					fmt.Fprint(w, `{"revision":8}`)
					return
				}
				fmt.Fprint(w, strings.Replace(agentMCPPage, `{"a":true,"z":9007199254740992}`, tc.observed, 1))
			})
			state := valueState(t, s, agentMCPValues())
			field := path.Root("tools").AtListIndex(0).AtName("fixed_json")
			if d := state.SetAttribute(t.Context(), field, types.StringValue(tc.prior)); d.HasError() {
				t.Fatal(d)
			}
			read := resource.ReadResponse{State: state}
			r.Read(t.Context(), resource.ReadRequest{State: state}, &read)
			var got types.String
			read.Diagnostics.Append(read.State.GetAttribute(t.Context(), field, &got)...)
			if read.Diagnostics.HasError() || got.ValueString() != tc.want {
				t.Fatal("lost spelling or exact numeric drift", read.Diagnostics)
			}
			del := resource.DeleteResponse{State: read.State}
			r.Delete(t.Context(), resource.DeleteRequest{State: read.State}, &del)
			if del.Diagnostics.HasError() || writes != 1 {
				t.Fatal("could not disable server with exact arguments", del.Diagnostics)
			}
		})
	}
}
