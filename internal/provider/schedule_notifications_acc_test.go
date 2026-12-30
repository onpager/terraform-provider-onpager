package provider_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

func checkScheduleNotificationsCleared(c *client.Client, team, schedule string) error {
	v, err := c.GetScheduleNotifications(context.Background(), team, schedule)
	if err != nil {
		return err
	}
	if v.Week || v.Tomorrow || len(v.OncallChannelIDs) != 0 || len(v.ReviewerIDs) != 0 || v.Coverage != "rotations" {
		return fmt.Errorf("destroy left schedule summaries, recipients or coverage settings in place")
	}
	return nil
}

// No active summary, reviewer or destination is created.
func TestAccScheduleNotifications(t *testing.T) {
	c, prefix := routingAccSetup(t)
	var team, schedule string
	config := func(clock string) string {
		return routingAccHeader + fmt.Sprintf(`
resource "onpager_team" "summary" {
 name = %q
}
resource "onpager_schedule" "summary" {
 team_id = onpager_team.summary.id
 name = %q
 enabled = false
}
resource "onpager_schedule_notifications" "main" {
 team_id = onpager_team.summary.id
 schedule_id = onpager_schedule.summary.id
 oncall_channel_ids = []
 tomorrow = false
 week = false
 zone = "Asia/Yekaterinburg"
 time = %q
 weekday = 0
 gaps_only = true
 coverage = "always"
 minimum = 2
}
`, prefix+"-summary", prefix+"-schedule", clock)
	}
	const addr = "onpager_schedule_notifications.main"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: routingAccFactories(),
		CheckDestroy: func(*terraform.State) error {
			return checkScheduleNotificationsCleared(c, team, schedule)
		},
		Steps: []resource.TestStep{
			{Config: config("01:15"), Check: func(s *terraform.State) error {
				team = s.RootModule().Resources["onpager_team.summary"].Primary.ID
				schedule = s.RootModule().Resources["onpager_schedule.summary"].Primary.ID
				return resource.TestCheckResourceAttr(addr, "revision", "2")(s)
			}},
			{ResourceName: addr, ImportState: true, ImportStateVerify: true},
			{Config: config("01:15"), PlanOnly: true},
			{Config: config("05:30"), Check: resource.TestCheckResourceAttr(addr, "time", "05:30")},
			{Config: config("05:30"), PreConfig: func() {
				v, err := c.GetScheduleNotifications(t.Context(), team, schedule)
				if err != nil {
					t.Fatal(err)
				}
				drift := v.ScheduleNotificationsInput
				drift.Time = "07:00"
				if _, err = c.PutScheduleNotifications(t.Context(), team, schedule, v.Revision, drift); err != nil {
					t.Fatal(err)
				}
				_, err = c.PutScheduleNotifications(t.Context(), team, schedule, v.Revision, v.ScheduleNotificationsInput)
				var api *client.APIError
				if !errors.As(err, &api) || api.StatusCode != 412 {
					t.Fatalf("expected stale notification revision to be rejected, got %v", err)
				}
			}, Check: resource.TestCheckResourceAttr(addr, "time", "05:30")},
			{Config: config("05:30"), PlanOnly: true},
		},
	})
}
