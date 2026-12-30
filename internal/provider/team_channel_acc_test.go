package provider_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

// Both addresses must be unused and approved for the same test principal.
// Terraform never creates grants or changes the identity between operations.
func TestAccTeamChannel(t *testing.T) {
	c, prefix := routingAccSetup(t)
	team := os.Getenv("ONPAGER_ACC_CHANNEL_TEAM_ID")
	first, second := os.Getenv("ONPAGER_ACC_TEAM_CHANNEL_ADDRESS"), os.Getenv("ONPAGER_ACC_TEAM_CHANNEL_ADDRESS_2")
	if team == "" || first == "" || second == "" {
		t.Skip("requires a disposable channel team and two unused test addresses")
	}
	var addresses [2]client.TeamChannelAddress
	for i, s := range []string{first, second} {
		if err := json.Unmarshal([]byte(s), &addresses[i]); err != nil {
			t.Fatal("invalid address fixture")
		}
	}
	if reflect.DeepEqual(addresses[0], addresses[1]) {
		t.Fatal("test addresses must be distinct")
	}
	const addr = "onpager_team_channel.main"
	config := func(raw string, alerts, linked bool) string {
		// Encode fixture values without HCL template interpolation.
		hcl := routingAccHeader + fmt.Sprintf(`
resource "onpager_team_channel" "main" {
 team_id = %q
 address = jsondecode(base64decode(%q))
 label = %q
 alerts = %t
 oncall = true
}
`, team, base64.StdEncoding.EncodeToString([]byte(raw)), prefix, alerts)
		if linked {
			hcl += fmt.Sprintf(`
resource "onpager_service" "linked" {
 team_id = onpager_team_channel.main.team_id
 name = %q
}
resource "onpager_service_alert_channel" "linked" {
 service_id = onpager_service.linked.id
 team_channel_id = onpager_team_channel.main.id
}
resource "onpager_schedule" "linked" {
 team_id = onpager_team_channel.main.team_id
 name = %q
 enabled = false
}
resource "onpager_schedule_handover" "linked" {
 team_id = onpager_schedule.linked.team_id
 schedule_id = onpager_schedule.linked.id
 enabled = false
 oncall_channel_ids = [onpager_team_channel.main.id]
}
resource "onpager_schedule_notifications" "linked" {
 team_id = onpager_schedule.linked.team_id
 schedule_id = onpager_schedule.linked.id
 oncall_channel_ids = [onpager_team_channel.main.id]
 tomorrow = false
 week = false
 zone = "UTC"
 time = "16:30"
 weekday = 5
 gaps_only = false
 coverage = "rotations"
 minimum = 1
}
`, prefix+"-svc", prefix+"-schedule")
		}
		return hcl
	}
	var id string
	check := func(i int, alerts, linked bool) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			got := s.RootModule().Resources[addr].Primary.ID
			if id == "" {
				id = got
			}
			if got != id {
				return errors.New("channel change replaced its UUID")
			}
			v, err := c.GetTeamChannel(t.Context(), team, id)
			if err != nil {
				return err
			}
			if v.Alerts != alerts || !v.Oncall || !reflect.DeepEqual(v.Address, addresses[i]) || v.Label == nil || *v.Label != prefix {
				return errors.New("stored channel differs from the configuration")
			}
			if linked {
				var e *client.APIError
				if err := c.DeleteTeamChannel(t.Context(), team, id, v.Revision); !errors.As(err, &e) || e.StatusCode != 409 {
					return fmt.Errorf("expected 409 for referenced channel, got %v", err)
				}
			}
			return nil
		}
	}
	importStep := resource.TestStep{ResourceName: addr, ImportState: true, ImportStateVerify: true, ImportStateIdFunc: func(*terraform.State) (string, error) { return team + "/" + id, nil }}
	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: routingAccFactories(), CheckDestroy: func(*terraform.State) error {
		_, err := c.GetTeamChannel(context.Background(), team, id)
		if !client.IsNotFound(err) {
			return fmt.Errorf("expected channel absence after graph cleanup, got %v", err)
		}
		return nil
	}, Steps: []resource.TestStep{
		{Config: config(first, false, false), Check: check(0, false, false)}, importStep,
		{Config: config(first, false, false), PlanOnly: true},
		{Config: config(first, true, false), Check: check(0, true, false)},
		{Config: config(second, true, false), Check: check(1, true, false)}, importStep,
		{Config: config(second, true, true), Check: check(1, true, true)},
		{Config: config(second, true, true), PreConfig: func() {
			v, err := c.GetTeamChannel(t.Context(), team, id)
			if err != nil {
				t.Fatal(err)
			}
			// Simulate an authorized label edit while the channel is in use.
			label := prefix + "-external"
			key := fmt.Sprintf("e0d672af-cd26-490b-94bc-%012x", rand.Uint64N(1<<48))
			_, err = c.UpdateTeamChannel(t.Context(), team, id, v.Revision, key, client.TeamChannelInput{Alerts: true, Oncall: true, Label: &label})
			if err != nil {
				t.Fatal(err)
			}
			var api *client.APIError
			if err := c.DeleteTeamChannel(t.Context(), team, id, v.Revision); !errors.As(err, &api) || api.StatusCode != 412 {
				t.Fatalf("expected stale channel deletion to fail with HTTP 412, got %v", err)
			}
		}, Check: check(1, true, true)},
		{Config: config(second, true, true), PlanOnly: true},
	}})
}
