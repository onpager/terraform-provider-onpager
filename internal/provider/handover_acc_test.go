package provider_test

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

// No rotations, memberships or destinations are configured: this lifecycle is passive.
func TestAccScheduleHandover(t *testing.T) {
	c, prefix := routingAccSetup(t)
	var team, schedule, sibling string
	var siblingRevision int64
	config := func(active, enabled bool) string {
		return routingAccHeader + fmt.Sprintf(`
resource "onpager_team" "handover" {
 name = %q
 active = %t
}


resource "onpager_schedule" "handover" {
 team_id = onpager_team.handover.id
 name = %q
 enabled = %t
}
resource "onpager_schedule_handover" "main" {
 team_id = onpager_team.handover.id
 schedule_id = onpager_schedule.handover.id
 enabled = false
 oncall_channel_ids = []
}
`, prefix+"-handover", active, prefix+"-schedule", enabled)
	}
	readSibling := func() error {
		v, err := c.GetScheduleHandover(context.Background(), team, sibling)
		if err != nil {
			return err
		}
		if v.Revision != siblingRevision || v.Enabled || len(v.OncallChannelIDs) != 0 {
			return fmt.Errorf("unmanaged sibling handover changed")
		}
		return nil
	}
	t.Cleanup(func() {
		if sibling != "" {
			v, err := c.GetSchedule(context.Background(), sibling)
			if err != nil {
				t.Error(err)
				return
			}
			if _, err = c.DisableSchedule(context.Background(), sibling, v.Revision); err != nil {
				t.Error(err)
			}
		}
	})
	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: routingAccFactories(), CheckDestroy: func(*terraform.State) error {
		v, err := c.GetScheduleHandover(context.Background(), team, schedule)
		if err != nil {
			return err
		}
		if v.Revision < 1 || v.Enabled || len(v.OncallChannelIDs) != 0 {
			return fmt.Errorf("handover destroy did not confirm canonical cleanup")
		}
		return readSibling()
	}, Steps: []resource.TestStep{
		{Config: config(true, true), Check: func(s *terraform.State) error {
			team = s.RootModule().Resources["onpager_team.handover"].Primary.ID
			schedule = s.RootModule().Resources["onpager_schedule.handover"].Primary.ID
			v, err := c.CreateSchedule(context.Background(), team, prefix+"-sibling", nil, "")
			if err != nil {
				return err
			}
			sibling = v.ID
			h, err := c.PutScheduleHandover(context.Background(), team, sibling, client.ScheduleHandover{})
			siblingRevision = h.Revision
			return err
		}},
		{ResourceName: "onpager_schedule_handover.main", ImportState: true, ImportStateVerify: true},
		{Config: config(true, true), PlanOnly: true},
		{Config: config(true, false), Check: func(*terraform.State) error { return readSibling() }},
		{Config: config(false, false), Check: func(*terraform.State) error { return readSibling() }},
		{ResourceName: "onpager_schedule_handover.main", ImportState: true, ImportStateVerify: true},
		{Config: config(false, false), PlanOnly: true},
	}})
}

// The supplied channel is only referenced by a new, disabled test schedule.
// Neither the existing team nor its channel is managed by this test.
func TestAccScheduleHandoverChannels(t *testing.T) {
	c, prefix := routingAccSetup(t)
	team, channel := os.Getenv("ONPAGER_ACC_CHANNEL_TEAM_ID"), os.Getenv("ONPAGER_ACC_ONCALL_TEAM_CHANNEL_ID")
	if team == "" || channel == "" {
		t.Skip("requires ONPAGER_ACC_CHANNEL_TEAM_ID and ONPAGER_ACC_ONCALL_TEAM_CHANNEL_ID for an on-call channel on a disposable team")
	}
	var schedule string
	config := func(selected bool) string {
		channels := "[]"
		if selected {
			channels = fmt.Sprintf("[%q]", channel)
		}
		return routingAccHeader + fmt.Sprintf(`
resource "onpager_schedule" "handover" {
 team_id = %q
 name = %q
 enabled = false
}
resource "onpager_schedule_handover" "main" {
 team_id = onpager_schedule.handover.team_id
 schedule_id = onpager_schedule.handover.id
 enabled = false
 oncall_channel_ids = %s
}
resource "onpager_schedule_notifications" "main" {
 team_id = onpager_schedule.handover.team_id
 schedule_id = onpager_schedule.handover.id
 oncall_channel_ids = %s
 tomorrow = false
 week = false
 zone = "UTC"
 time = "16:30"
 weekday = 5
 gaps_only = false
 coverage = "rotations"
 minimum = 1
}
`, team, prefix+"-handover", channels, channels)
	}
	sizes := func(count string) resource.TestCheckFunc {
		return resource.ComposeTestCheckFunc(
			resource.TestCheckResourceAttr("onpager_schedule_handover.main", "oncall_channel_ids.#", count),
			resource.TestCheckResourceAttr("onpager_schedule_notifications.main", "oncall_channel_ids.#", count),
		)
	}
	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: routingAccFactories(), CheckDestroy: func(*terraform.State) error {
		v, err := c.GetScheduleHandover(context.Background(), team, schedule)
		if err != nil {
			return err
		}
		if v.Enabled || len(v.OncallChannelIDs) != 0 {
			return fmt.Errorf("retirement retained handover selections")
		}
		return checkScheduleNotificationsCleared(c, team, schedule)
	}, Steps: []resource.TestStep{
		{Config: config(true), Check: func(s *terraform.State) error {
			schedule = s.RootModule().Resources["onpager_schedule.handover"].Primary.ID
			return sizes("1")(s)
		}},
		{ResourceName: "onpager_schedule_handover.main", ImportState: true, ImportStateVerify: true},
		{ResourceName: "onpager_schedule_notifications.main", ImportState: true, ImportStateVerify: true},
		{Config: config(false), Check: sizes("0")},
		{Config: config(true), Check: sizes("1")},
		{PreConfig: func() {
			v, err := c.GetScheduleHandover(t.Context(), team, schedule)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = c.PutScheduleHandover(t.Context(), team, schedule, client.ScheduleHandover{Revision: v.Revision}); err != nil {
				t.Fatal(err)
			}
			n, err := c.GetScheduleNotifications(t.Context(), team, schedule)
			if err != nil {
				t.Fatal(err)
			}
			n.OncallChannelIDs = []string{}
			if _, err = c.PutScheduleNotifications(t.Context(), team, schedule, n.Revision, n.ScheduleNotificationsInput); err != nil {
				t.Fatal(err)
			}
		}, Config: config(true), Check: sizes("1")},
		{Config: config(true), PlanOnly: true},
	}})
}
