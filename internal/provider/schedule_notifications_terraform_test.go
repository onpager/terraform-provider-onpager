package provider_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

// Exercise unknown channel references and omission of optional reviewers with
// Terraform itself. This fixture has no access to a real delivery destination.
func TestScheduleNotificationsTerraformLifecycle(t *testing.T) {
	binary, err := exec.LookPath("terraform")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TF_ACC_TERRAFORM_PATH", binary)
	t.Setenv("TF_ACC_PROVIDER_NAMESPACE", "onpager")
	var mu sync.Mutex
	var saved client.ScheduleNotifications
	if err := json.Unmarshal([]byte(emptyNotifications), &saved); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if q.URL.RequestURI() != "/v1/teams/"+fTeam+"/schedules/"+fService+"/notifications" {
			t.Errorf("unexpected request %s %s", q.Method, q.URL)
			w.WriteHeader(404)
			return
		}
		switch q.Method {
		case http.MethodGet:
		case http.MethodPut:
			if q.Header.Get("If-Match") != fmt.Sprintf(`"%d"`, saved.Revision) {
				w.WriteHeader(412)
				return
			}
			var in client.ScheduleNotificationsInput
			if json.NewDecoder(q.Body).Decode(&in) != nil || in.OncallChannelIDs == nil {
				w.WriteHeader(422)
				return
			}
			saved.ScheduleNotificationsInput = in
			saved.Revision++
		default:
			w.WriteHeader(405)
			return
		}
		w.Header().Set("ETag", fmt.Sprintf(`"%d"`, saved.Revision))
		json.NewEncoder(w).Encode(saved)
	}))
	t.Cleanup(server.Close)
	t.Setenv("ONPAGER_ENDPOINT", server.URL)
	t.Setenv("ONPAGER_TOKEN", "fixture-token")

	config := func(selected bool) string {
		channels, reviewers := "[]", ""
		if selected {
			channels = "[terraform_data.channel.output]"
			reviewers = fmt.Sprintf("reviewer_ids = [%q]", fTeam)
		}
		return routingAccHeader + fmt.Sprintf(`
resource "terraform_data" "channel" { input = %q }
resource "onpager_schedule_notifications" "main" {
 team_id = %q
 schedule_id = %q
 oncall_channel_ids = %s
 %s
 zone = "Europe/Berlin"
 time = "00:30"
 tomorrow = %t
 week = false
 weekday = 0
 gaps_only = false
 coverage = "always"
 minimum = 1
}
`, fOtherTeam, fTeam, fService, channels, reviewers, selected)
	}
	const addr = "onpager_schedule_notifications.main"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: routingAccFactories(),
		CheckDestroy: func(*terraform.State) error {
			mu.Lock()
			defer mu.Unlock()
			if saved.Tomorrow || saved.Week || len(saved.OncallChannelIDs) != 0 || len(saved.ReviewerIDs) != 0 || saved.Coverage != "rotations" {
				return fmt.Errorf("destroy left configured summaries or reviewers")
			}
			return nil
		},
		Steps: []resource.TestStep{
			{Config: config(true), Check: resource.TestCheckResourceAttr(addr, "oncall_channel_ids.#", "1")},
			{ResourceName: addr, ImportState: true, ImportStateVerify: true},
			{Config: config(true), PlanOnly: true},
			{Config: config(false), Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(addr, "reviewer_ids.#", "0"),
				resource.TestCheckResourceAttr(addr, "oncall_channel_ids.#", "0"),
			)},
			{Config: config(false), PlanOnly: true},
			{Config: config(true), Check: resource.TestCheckResourceAttr(addr, "reviewer_ids.#", "1")},
		},
	})
}
