package provider_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

// The rule stays disabled. Only its configuration changes, with no preview,
// alert traffic or edits to the optional active team fixture.
func TestAccCorrelationRule(t *testing.T) {
	c, prefix := routingAccSetup(t)
	team := os.Getenv("ONPAGER_ACC_CORRELATION_TEAM_ID")
	const addr = "onpager_correlation_rule.fixture"
	name := prefix + "-correlation"
	config := func(cap int, scoped bool) string {
		key := `fields = ["zone/name", "db.id"]`
		if scoped {
			key = fmt.Sprintf("team_id = %q\n include_service = true", team)
		}
		return routingAccHeader + fmt.Sprintf(`
resource "onpager_correlation_rule" "fixture" {
 name = %q
 all_integrations = true
 expression = "false"
 window_minutes = 15
 enabled = false
 grouping_enabled = true
 grouping_max_minutes = %d
 %s
}
`, name, cap, key)
	}
	var id string
	cleanup := func() error {
		if id == "" {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		v, err := c.GetCorrelationRule(ctx, id)
		if client.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		return c.DeleteCorrelationRule(ctx, id, v.Revision)
	}
	t.Cleanup(func() {
		if err := cleanup(); err != nil {
			t.Errorf("delete owned correlation fixture: %v", err)
		}
	})
	capture := func(s *terraform.State) error {
		got := s.RootModule().Resources[addr].Primary.ID
		if got == "" || id != "" && id != got {
			return fmt.Errorf("missing or replaced correlation rule UUID")
		}
		id = got
		return nil
	}
	check := func(k, val string) resource.TestCheckFunc { return resource.TestCheckResourceAttr(addr, k, val) }
	imported := resource.TestStep{ResourceName: addr, ImportState: true, ImportStateVerify: true}
	fixed, sliding := config(0, false), config(60, false)
	steps := []resource.TestStep{
		{Config: fixed, Check: resource.ComposeTestCheckFunc(capture, check("enabled", "false"), check("grouping_max_minutes", "0"), check("fields.0", "zone/name"))},
		imported,
		{Config: fixed, PlanOnly: true},
		{Config: sliding, Check: resource.ComposeTestCheckFunc(capture, check("grouping_max_minutes", "60"))},
		{Config: sliding, PlanOnly: true},
	}
	if team != "" {
		scoped := config(60, true)
		steps = append(steps, resource.TestStep{Config: scoped, Check: resource.ComposeTestCheckFunc(capture, check("team_id", team), check("fields.#", "0"), check("include_service", "true"))}, imported, resource.TestStep{Config: scoped, PlanOnly: true})
	} else {
		t.Log("team scope skipped without ONPAGER_ACC_CORRELATION_TEAM_ID")
	}
	steps = append(steps,
		resource.TestStep{Config: fixed, Check: resource.ComposeTestCheckFunc(capture, resource.TestCheckNoResourceAttr(addr, "team_id"), check("grouping_max_minutes", "0"))},
		resource.TestStep{PreConfig: func() {
			v, err := c.GetCorrelationRule(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			drift := v.CorrelationRuleInput
			drift.Fields = []string{"db.id", "zone/name"}
			if _, err = c.UpdateCorrelationRule(t.Context(), id, v.Revision, drift); err != nil {
				t.Fatal(err)
			}
			_, err = c.UpdateCorrelationRule(t.Context(), id, v.Revision, v.CorrelationRuleInput)
			var conflict *client.APIError
			if !errors.As(err, &conflict) || conflict.StatusCode != 412 {
				t.Fatalf("stale PATCH was not rejected with 412: %v", err)
			}
		}, Config: fixed, Check: resource.ComposeTestCheckFunc(capture, check("fields.0", "zone/name"))},
		resource.TestStep{Config: fixed, PlanOnly: true},
	)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: routingAccFactories(),
		CheckDestroy: func(*terraform.State) error {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if _, err := c.GetCorrelationRule(ctx, id); !client.IsNotFound(err) {
				return fmt.Errorf("correlation rule deletion unconfirmed: %v", err)
			}
			return nil
		},
		Steps: steps,
	})
}
