package provider_test

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

// New local users and service accounts remain inactive after the test.
// Only run on an isolated tenant prepared to retain these identities.
func TestAccDirectoryRequest(t *testing.T) {
	if os.Getenv("ONPAGER_ACC_DIRECTORY_DISPOSABLE") != "1" {
		t.Skip("requires ONPAGER_ACC_DIRECTORY_DISPOSABLE=1")
	}
	c, prefix := routingAccSetup(t)
	// The random suffix isolates each run. Each operation has its own UUID.
	key := func(n int) string { return fmt.Sprintf("aabbccdd-e123-4a56-8b%02d-%s", n, prefix[len(prefix)-12:]) }
	const password = "tfacc-synthetic-initial-password"
	cfg := func(v int) string {
		return routingAccHeader + fmt.Sprintf(`
resource "onpager_service_account" "test" {
 display_name = %[1]q
 request_id = %[2]q
}
resource "onpager_group" "test" {
 key = %[1]q
 name = %[1]q
 request_id = %[3]q
}
resource "onpager_oidc_group_mapping" "test" {
 group_id = onpager_group.test.id
 provider_slug = "primary"
 issuer = "https://idp.example.invalid"
 client_id = "onpager"
 external_key = %[1]q
 request_id = %[4]q
}
resource "onpager_user" "test" {
 login = %[1]q
 display_name = %[1]q
 initial_password = %[5]q
 request_id = %[6]q
}
`, prefix, key(v+1), key(v+2), key(v+3), password, key(v+5))
	}
	var account, group, mapping, user string
	check := func(s *terraform.State) error {
		id := func(typ string) string { return s.RootModule().Resources["onpager_"+typ+".test"].Primary.ID }
		account, group, mapping, user = id("service_account"), id("group"), id("oidc_group_mapping"), id("user")
		ctx := t.Context()
		a, err := c.CreateServiceAccount(ctx, client.ServiceAccountInput{DisplayName: prefix, RequestID: key(1)})
		if err != nil || a.ID != account {
			return fmt.Errorf("account replay failed: %v", err)
		}
		g, err := c.CreateGroup(ctx, client.GroupInput{Key: prefix, Name: prefix, RequestID: key(2)})
		if err != nil || g.ID != group {
			return fmt.Errorf("group replay failed: %v", err)
		}
		m, err := c.CreateOIDCGroupMapping(ctx, group, client.OIDCGroupMappingInput{ProviderSlug: "primary", Issuer: "https://idp.example.invalid", ClientID: "onpager", ExternalKey: prefix, RequestID: key(3)})
		if err != nil || m.ID != mapping {
			return fmt.Errorf("OIDC mapping replay failed: %v", err)
		}
		_, err = c.CreateLocalUser(ctx, client.LocalUserInput{DisplayName: prefix, Login: prefix, Password: password, RequestID: key(5)})
		var api *client.APIError
		if !errors.As(err, &api) || api.StatusCode != 409 || api.Code != "idempotency_key_reused" {
			return fmt.Errorf("expected a single-use user request key, got %v", err)
		}
		return nil
	}
	unchanged := func(s *terraform.State) error {
		for typ, expected := range map[string]string{"group": group, "service_account": account, "oidc_group_mapping": mapping, "user": user} {
			if s.RootModule().Resources["onpager_"+typ+".test"].Primary.ID != expected {
				return fmt.Errorf("request key change replaced %s", typ)
			}
		}
		return nil
	}
	importStep := func(typ string) resource.TestStep {
		step := resource.TestStep{ResourceName: "onpager_" + typ + ".test", ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"request_id"}}
		if typ == "oidc_group_mapping" {
			step.ImportStateIdFunc = func(*terraform.State) (string, error) { return group + "/" + mapping, nil }
		}
		return step
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: routingAccFactories(),
		Steps: []resource.TestStep{
			{Config: cfg(0), Check: check},
			{Config: cfg(0), PlanOnly: true},
			{Config: strings.Replace(cfg(0), "login = "+fmt.Sprintf("%q", prefix), "login = "+fmt.Sprintf("%q", prefix+"-new"), 1), PlanOnly: true, ExpectError: regexp.MustCompile("Use a fresh request_id on replacement")},
			importStep("service_account"), importStep("group"), importStep("oidc_group_mapping"), importStep("user"),
			{Config: cfg(10), Check: unchanged}, {Config: cfg(10), PlanOnly: true},
		},
		CheckDestroy: func(*terraform.State) error {
			if _, err := c.GetGroup(t.Context(), group); !client.IsNotFound(err) {
				return fmt.Errorf("group was not deleted: %v", err)
			}
			a, err := c.GetServiceAccount(t.Context(), account)
			if err != nil || a.Active {
				return fmt.Errorf("account retirement: %v", err)
			}
			u, err := c.GetManagedUser(t.Context(), user)
			if err != nil || u.Active {
				return fmt.Errorf("user retirement: %v", err)
			}
			return nil
		},
	})
}
