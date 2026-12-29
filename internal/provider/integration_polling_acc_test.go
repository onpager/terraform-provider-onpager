package provider_test

import (
	"fmt"
	"os"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

func TestAccPollingCredentials(t *testing.T) {
	if os.Getenv("ONPAGER_ACC_POLLING_DISPOSABLE") != "1" {
		t.Skip("requires ONPAGER_ACC_POLLING_DISPOSABLE=1 and a configured credential keyring")
	}
	for _, kind := range []string{"alertmanager", "prometheus"} {
		t.Run(kind, func(t *testing.T) {
			c, prefix := routingAccSetup(t)
			const addr = "onpager_integration.test"
			auth := `auth_kind = "bearer"
    token = "synthetic-polling-key"`
			suffix := "/api/v2/alerts"
			if kind == "prometheus" {
				auth = `auth_kind = "basic"
    username = "fixture"
    password = ""`
				suffix = "/api/v1/alerts"
			}
			config := func(url string, version int) string {
				return routingAccHeader + fmt.Sprintf(`
resource "onpager_integration" "test" {
 name=%q
 source_kind=%q
 enabled=false
 polling={
  enabled=false
  base_url=%q
  credential_version=%d
  %s
 }
}
`, prefix, kind, url, version, auth)
			}
			const first = "https://first.example.invalid"
			const other = "https://other.example.invalid"
			var id string
			check := func(url string) resource.TestCheckFunc {
				return func(s *terraform.State) error {
					current := s.RootModule().Resources[addr].Primary.ID
					if id != "" && current != id {
						return fmt.Errorf("polling replaced the integration")
					}
					id = current
					v, err := c.GetIntegration(t.Context(), id)
					if err != nil || v.Enabled || v.Polling == nil || v.Polling.Enabled || !v.Polling.HasSecret || v.Polling.BaseURL != url {
						return fmt.Errorf("unexpected disabled polling settings: %v", err)
					}
					return nil
				}
			}
			drift := func() {
				v, err := c.GetIntegration(t.Context(), id)
				if err != nil {
					t.Fatal(err)
				}
				secret := "synthetic-external-credential"
				poll := &client.IntegrationPollingInput{BaseURL: other, IntervalSeconds: 60, AuthKind: "bearer", Token: &secret}
				if kind == "prometheus" {
					poll.AuthKind, poll.Token, poll.Username, poll.Password = "basic", nil, "fixture", &secret
				}
				if _, err = c.UpdateIntegration(t.Context(), id, v.Revision, client.IntegrationPatch{Polling: poll}); err != nil {
					t.Fatal(err)
				}
			}
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: routingAccFactories(),
				Steps: []resource.TestStep{
					{Config: config("HTTPS://first.example.invalid/", 1), Check: check(first)},
					{Config: config(first+"/prefix", 1), Check: check(first + "/prefix")},
					{Config: config(other, 1), PlanOnly: true, ExpectError: regexp.MustCompile("Confirm credentials for the new polling address")},
					{PreConfig: drift, Config: config(other, 1), PlanOnly: true, ExpectError: regexp.MustCompile("Confirm credentials for the new polling address")},
					{Config: config(first, 1), Check: check(first)},
					{PreConfig: drift, Config: config(other, 2), Check: check(other)},
					{Config: config(other+suffix+"/", 2), PlanOnly: true, ExpectError: regexp.MustCompile("Unexpected alerts API path")},
					{Config: config(other, 2), PlanOnly: true},
				},
				CheckDestroy: func(*terraform.State) error {
					if _, err := c.GetIntegration(t.Context(), id); !client.IsNotFound(err) {
						return fmt.Errorf("integration was not retired: %v", err)
					}
					return nil
				},
			})
		})
	}
}
