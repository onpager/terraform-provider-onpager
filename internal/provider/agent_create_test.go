package provider_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	onpager "github.com/onpager/terraform-provider-onpager/internal/provider"
)

func TestAgentCreateLostResponseReportsOnlyAttemptedIdentity(t *testing.T) {
	for _, tc := range []struct {
		name      string
		r         resource.Resource
		values    map[string]attr.Value
		preflight bool
	}{
		{"MCP", onpager.NewAgentMCPServerResource(), agentMCPValues(), false},
		{"scenario", onpager.NewAgentScenarioResource(), sharedScenarioValues(), false},
		{"profile", onpager.NewAgentProfileResource(), agentProfileValues(), false},
		{"validation", onpager.NewAgentProfileResource(), agentProfileValues(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attempted := make(chan string, 3)
			s := configuredResource(t, tc.r, func(w http.ResponseWriter, q *http.Request) {
				var in struct {
					ID string `json:"id"`
				}
				if json.NewDecoder(q.Body).Decode(&in) != nil {
					t.Error("could not read request")
				}
				if in.ID == "" {
					in.ID = path.Base(q.URL.Path)
				}
				if q.URL.Path == "/v1/agent/profiles/validate" && !tc.preflight {
					fmt.Fprint(w, profileConfirmation(in.ID, 0))
					return
				}
				attempted <- in.ID
				panic(http.ErrAbortHandler)
			})
			v := tc.values
			v["id"], v["revision"] = types.StringUnknown(), types.Int64Unknown()
			if tc.name == "MCP" {
				v["has_token"] = types.BoolUnknown()
			}
			plan := valueState(t, s, v)
			cfg := tfsdk.Config{Schema: s, Raw: plan.Raw}
			if tc.name == "MCP" {
				v["token"] = types.StringValue("fixture-private-key")
				cfg.Raw = valueState(t, s, v).Raw
			} else if tc.name != "scenario" {
				cfg = agentProfileConfig(t, s, v, true)
			}
			resp := resource.CreateResponse{State: tfsdk.State{Schema: s}}
			tc.r.Create(t.Context(), resource.CreateRequest{Plan: tfsdk.Plan{Schema: s, Raw: plan.Raw}, Config: cfg}, &resp)
			if len(attempted) != 1 || !resp.Diagnostics.HasError() || !resp.State.Raw.IsNull() {
				t.Fatal("failed requests must not be replayed or adopted")
			}
			id := <-attempted
			msg := fmt.Sprint(resp.Diagnostics)
			if len(id) != 36 || strings.Contains(msg, "fixture-private-key") || strings.Contains(msg, "Shared prompt.") || strings.Contains(msg, "test-token") {
				t.Fatal("invalid attempted identity or private data in diagnostic")
			}
			if strings.Contains(msg, id) == tc.preflight || strings.Contains(msg, "import") == tc.preflight {
				t.Fatal("only an uncertain write must report the generated UUID with recovery guidance")
			}
		})
	}
}
