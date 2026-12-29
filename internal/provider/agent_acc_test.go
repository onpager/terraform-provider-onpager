package provider_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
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
	const fixed = `{"exact":0.12345678901234567890123,"nested":[{"id":-9007199254740993},"9007199254740993",1.002e-400,1e400],"source_id":9007199254740993}`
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
   description = "Read logs, revision %[2]d"
   fixed_json = %[5]q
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
`, alias, version, team, base, fixed)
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
	checkFixed := func(_ *terraform.State) error {
		m, found, err := c.GetAgentMCPServer(t.Context(), serverID)
		if err != nil || !found || len(m.Tools) != 1 || string(m.Tools[0].Fixed) != fixed {
			return fmt.Errorf("MCP fixed argument type or value changed: %v", err)
		}
		return nil
	}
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
			return checkFixed(nil)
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
				resource.TestCheckResourceAttr(override, "profile_enabled", "true"),
				resource.TestCheckResourceAttr(mcp, "tools.0.fixed_json", fixed), checkFixed,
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
				resource.TestCheckResourceAttr(mcp, "tools.0.fixed_json", fixed), checkFixed,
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

// Keep the profile outside the Terraform graph so refresh cannot recreate
// it when the administrator disables it before the team resets its prompt.
func TestAccAgentDisabledProfileOverride(t *testing.T) {
	team := os.Getenv("ONPAGER_ACC_AGENT_TEAM_ID")
	if team == "" {
		t.Skip("requires ONPAGER_ACC_AGENT_TEAM_ID for a disposable team")
	}
	c, prefix := routingAccSetup(t)
	suffix := prefix[len(prefix)-12:]
	profileID := "35dd4bc8-c8c1-4ce0-b81e-" + suffix
	scenarioID := "bc52fdb7-5098-4ab9-842a-" + suffix
	profile, err := c.SaveAgentProfile(t.Context(), client.AgentProfileInput{
		AgentProfileSettings: client.AgentProfileSettings{ID: profileID, TeamID: &team, MaxTokens: 50000, MaxTools: 2, TimeoutSeconds: 60},
		OpenCode:             json.RawMessage(`{"model":"office/local","default_agent":"oncall","agents":{"oncall":{"system":"Inspect {{ .Scenario }}"}},"providers":{"office":{"package":"@opencode/ai/providers/openai-compatible","env":["LLM_KEY"],"settings":{"baseURL":"https://model.invalid/v1"}}}}`),
		Secrets:              map[string]string{"LLM_KEY": "synthetic-model-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	disabled := false
	t.Cleanup(func() {
		if !disabled {
			if e := c.DisableAgentProfile(context.Background(), profileID, profile.Revision); e != nil {
				t.Error(e)
			}
		}
	})
	shared := client.AgentScenario{Name: "tfacc_" + suffix, Enabled: true, Customizable: true, Profiles: []string{profileID}, Prompt: "Shared prompt.", ChatMode: "off"}
	scenario, err := c.PutAgentScenario(t.Context(), scenarioID, shared)
	if err != nil {
		t.Fatal(err)
	}
	shared.Enabled, shared.Profiles, shared.Revision = false, []string{}, scenario.Revision
	t.Cleanup(func() {
		if _, e := c.PutAgentScenario(context.Background(), scenarioID, shared); e != nil {
			t.Errorf("retire protected scenario: %v", e)
		}
	})
	const addr = "onpager_team_agent_scenario_override.test"
	config := routingAccHeader + fmt.Sprintf(`
resource "onpager_team_agent_scenario_override" "test" {
 team_id = %q
 scenario_id = %q
 prompt = "Stored instruction."
}
`, team, scenarioID)
	disable := func() {
		if err := c.DisableAgentProfile(t.Context(), profileID, profile.Revision); err != nil {
			t.Fatal(err)
		}
		disabled = true
		if _, err := c.PutAgentScenario(t.Context(), scenarioID, shared); err == nil || !strings.Contains(err.Error(), "agent_scenario_overrides_present") {
			t.Fatalf("expected protected shared publication to fail: %v", err)
		}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: routingAccFactories(),
		Steps: []resource.TestStep{
			{Config: config, Check: resource.TestCheckResourceAttr(addr, "profile_enabled", "true")},
			{PreConfig: disable, Config: config, Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(addr, "prompt", "Stored instruction."),
				resource.TestCheckResourceAttr(addr, "profile_enabled", "false"),
				resource.TestCheckResourceAttr(addr, "override_revision", "1"))},
			{Config: config, PlanOnly: true},
			{ResourceName: addr, ImportState: true, ImportStateVerify: true},
			{Config: strings.Replace(config, "Stored instruction.", "Edited.", 1), ExpectError: regexp.MustCompile("Team instruction cannot be written")},
			{Config: config, PlanOnly: true},
		},
		CheckDestroy: func(_ *terraform.State) error {
			v, e := c.GetTeamAgentScenario(t.Context(), team, scenarioID)
			if e != nil || v.ProfileEnabled || !v.Inherited || v.Prompt != "" || v.Revision != scenario.Revision || v.OverrideRevision != 2 {
				return fmt.Errorf("reset did not preserve the disabled binding and restore inheritance: %v", e)
			}
			return nil
		},
	})
}
