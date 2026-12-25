package provider_test

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

// An isolated team lets a configuration-only service account exercise both
// scopes without granting team creation, investigation or external I/O.
func TestAccAgentConfiguration(t *testing.T) {
	team := os.Getenv("ONPAGER_ACC_AGENT_TEAM_ID")
	if team == "" {
		t.Skip("requires ONPAGER_ACC_AGENT_TEAM_ID for a disposable team")
	}
	c, prefix := routingAccSetup(t)
	alias := "tfacc_" + prefix[len(prefix)-10:]
	const (
		mcp      = "onpager_agent_mcp_server.test"
		profile  = "onpager_agent_profile.test"
		scenario = "onpager_agent_scenario.test"
		override = "onpager_team_agent_scenario_override.test"
	)
	var serverID, profileID, scenarioID string
	cfg := func(version int, base string, customize bool) string {
		hcl := routingAccHeader + fmt.Sprintf(`
resource "onpager_agent_mcp_server" "test" {
 name          = %[1]q
 url           = "https://logs.invalid/mcp"
 enabled       = true
 token         = "synthetic-mcp-%[2]d"
 token_version = %[2]d
 tools = [{
   name = "search"
   description = "Read logs"
   fixed_json = jsonencode({limit = %[2]d})
 }]
}
resource "onpager_agent_profile" "test" {
 team_id = %[3]q
 opencode_json = jsonencode({
   model = "office/local"
   default_agent = "oncall"
   agents = {oncall={system="Inspect {{ .Scenario }}"}}
   providers = { office={
     package="@opencode/ai/providers/openai-compatible"
     env=["LLM_KEY"]
     settings={baseURL="https://model.invalid/v1"}
   }}
 })
 grants = {(onpager_agent_mcp_server.test.name) = ["search"]}
 secrets = {LLM_KEY = "synthetic-model-%[2]d"}
 secrets_version = %[2]d
 max_tools = %[2]d
}
resource "onpager_agent_scenario" "test" {
 name = %[1]q
 profiles = [onpager_agent_profile.test.id]
 prompt = %[4]q
 customizable = true
 chat_mode = "link"
}
`, alias, version, team, base)
		if customize {
			hcl += fmt.Sprintf(`
resource "onpager_team_agent_scenario_override" "test" {
 team_id = %q
 scenario_id = onpager_agent_scenario.test.id
 prompt = "Team prompt %d."
}
`, team, version)
		}
		return hcl
	}
	initial := cfg(1, "Shared.", true)
	rotated := cfg(2, "Shared.", true)
	final := cfg(2, "Revised.", false)
	checkOverride := func(prompt string) resource.TestCheckFunc {
		return func(_ *terraform.State) error {
			v, err := c.GetTeamAgentScenario(t.Context(), team, scenarioID)
			if err != nil {
				return err
			}
			if v.Inherited != (prompt == "") || v.Prompt != prompt {
				return fmt.Errorf("unexpected team prompt or inheritance after publication")
			}
			return nil
		}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: routingAccFactories(),
		CheckDestroy: func(*terraform.State) error {
			ctx := context.Background()
			s, found, err := c.GetAgentScenario(ctx, scenarioID)
			if err != nil {
				return err
			}
			if !found || s.Enabled || len(s.Profiles) != 0 {
				return fmt.Errorf("scenario was not disabled and detached")
			}
			if _, err = c.GetAgentProfile(ctx, profileID); !client.IsNotFound(err) {
				return fmt.Errorf("expected retired agent profile, got %v", err)
			}
			m, found, err := c.GetAgentMCPServer(ctx, serverID)
			if err != nil {
				return err
			}
			if !found || m.Enabled || m.HasToken {
				return fmt.Errorf("MCP server was not disabled or retained its token")
			}
			return nil
		},
		Steps: []resource.TestStep{
			{Config: initial, Check: resource.ComposeTestCheckFunc(
				func(s *terraform.State) error {
					records := s.RootModule().Resources
					serverID = records[mcp].Primary.ID
					profileID = records[profile].Primary.ID
					scenarioID = records[scenario].Primary.ID
					return nil
				},
				resource.TestCheckNoResourceAttr(mcp, "token"),
				resource.TestCheckNoResourceAttr(profile, "secrets.LLM_KEY"),
				resource.TestCheckResourceAttr(mcp, "has_token", "true"),
				checkOverride("Team prompt 1."),
			)},
			{Config: initial, PlanOnly: true},
			{ResourceName: mcp, ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"token_version"}},
			{ResourceName: profile, ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"secrets_version"}},
			{ResourceName: scenario, ImportState: true, ImportStateVerify: true},
			{ResourceName: override, ImportState: true, ImportStateVerify: true},
			{Config: rotated, Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(mcp, "revision", "2"),
				resource.TestCheckResourceAttr(profile, "revision", "2"),
				checkOverride("Team prompt 2."),
			)},
			{Config: cfg(2, "Blocked.", true), ExpectError: regexp.MustCompile("agent_scenario_overrides_present")},
			{Config: rotated, PlanOnly: true},
			{Config: cfg(2, "Shared.", false), Check: checkOverride("")},
			{Config: final, Check: resource.TestCheckResourceAttr(scenario, "revision", "2")},
			{PreConfig: func() {
				v, found, err := c.GetAgentScenario(t.Context(), scenarioID)
				if err != nil || !found {
					t.Fatalf("missing shared scenario: %v", err)
				}
				v.ChatMode = "summary"
				if _, err = c.PutAgentScenario(t.Context(), scenarioID, v); err != nil {
					t.Fatal(err)
				}
			}, Config: final, Check: resource.TestCheckResourceAttr(scenario, "revision", "4")},
			{Config: final, PlanOnly: true},
		},
	})
}
