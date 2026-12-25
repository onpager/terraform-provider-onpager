package provider_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	onpager "github.com/onpager/terraform-provider-onpager/internal/provider"
)

func TestAgentProtocolProtectsConfiguration(t *testing.T) {
	server := providerserver.NewProtocol6(onpager.New("test")())()
	resp, err := server.GetProviderSchema(t.Context(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range resp.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("%s: %s", d.Summary, d.Detail)
		}
	}
	for name, field := range map[string]string{
		"onpager_agent_mcp_server":             "token",
		"onpager_agent_profile":                "secrets",
		"onpager_agent_scenario":               "prompt",
		"onpager_team_agent_scenario_override": "prompt",
	} {
		t.Run(name, func(t *testing.T) {
			s := resp.ResourceSchemas[name]
			if s == nil || s.Block == nil {
				t.Fatal("missing configuration resource")
			}
			for _, a := range s.Block.Attributes {
				if a.Name != field {
					continue
				}
				if !a.Sensitive || a.WriteOnly != (field != "prompt") {
					t.Errorf("unexpected protection of %s: sensitive=%t, write-only=%t", field, a.Sensitive, a.WriteOnly)
				}
				return
			}
			t.Fatalf("missing %s", field)
		})
	}
}
