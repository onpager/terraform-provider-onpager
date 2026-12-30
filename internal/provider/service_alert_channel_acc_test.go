package provider_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

func TestAccServiceAlertChannel(t *testing.T) {
	c, prefix := routingAccSetup(t)
	team, first, second := os.Getenv("ONPAGER_ACC_CHANNEL_TEAM_ID"), os.Getenv("ONPAGER_ACC_TEAM_CHANNEL_ID"), os.Getenv("ONPAGER_ACC_TEAM_CHANNEL_ID_2")
	if team == "" || first == "" || second == "" {
		t.Skip("requires ONPAGER_ACC_CHANNEL_TEAM_ID, ONPAGER_ACC_TEAM_CHANNEL_ID and ONPAGER_ACC_TEAM_CHANNEL_ID_2 for two available channels in a disposable team")
	}
	if first == second {
		t.Fatal("two distinct team channel UUIDs are required")
	}
	// The fixture channels are only referenced from this new service.
	svc, err := c.CreateService(t.Context(), team, prefix+"-binding")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := c.DisableService(context.Background(), svc.ID); err != nil {
			t.Errorf("disable test service: %v", err)
		}
	})
	resource.Test(t, serviceAlertChannelLifecycle(t, c, svc.ID, first, second))
}

func TestServiceAlertChannelTerraformLifecycle(t *testing.T) {
	binary, err := exec.LookPath("terraform")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TF_ACC_TERRAFORM_PATH", binary)
	t.Setenv("TF_ACC_PROVIDER_NAMESPACE", "onpager")
	var mu sync.Mutex
	var binding client.ServiceAlertChannel
	keys := map[string]bool{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path := serviceBindingsPath
		if r.Method != "POST" {
			path += "/" + binding.ID
		}
		if r.URL.RequestURI() != path {
			t.Errorf("unexpected route %s %s", r.Method, r.URL)
			w.WriteHeader(400)
			return
		}
		if r.Method != "POST" && binding.Revision == 0 {
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error":{"code":"not_found"}}`)
			return
		}
		if (r.Method == "PUT" || r.Method == "DELETE") && r.Header.Get("If-Match") != fmt.Sprintf(`"%d"`, binding.Revision) {
			w.WriteHeader(412)
			fmt.Fprint(w, `{"error":{"code":"revision_conflict"}}`)
			return
		}
		switch r.Method {
		case "GET":
		case "POST", "PUT":
			key := r.Header.Get("Idempotency-Key")
			var input map[string]string
			if key == "" || keys[key] || json.NewDecoder(r.Body).Decode(&input) != nil || len(input) != 1 || input["team_channel_id"] == "" {
				t.Error("expected a fresh request key and an explicit team channel UUID")
				w.WriteHeader(400)
				return
			}
			keys[key] = true
			if r.Method == "POST" {
				binding.ID = fmt.Sprintf("%08x-1111-4111-8111-111111111111", len(keys))
				w.Header().Set("Location", serviceBindingsPath+"/"+binding.ID)
			}
			binding.TeamChannelID = input["team_channel_id"]
			binding.Revision++
		case "DELETE":
			binding.Revision = 0
			w.WriteHeader(204)
			return
		default:
			t.Error("unexpected binding method", r.Method)
			w.WriteHeader(405)
			return
		}
		w.Header().Set("ETag", fmt.Sprintf(`"%d"`, binding.Revision))
		if r.Method == "POST" {
			w.WriteHeader(201)
		}
		json.NewEncoder(w).Encode(binding)
	}))
	t.Cleanup(server.Close)
	t.Setenv("ONPAGER_ENDPOINT", server.URL)
	t.Setenv("ONPAGER_TOKEN", "fixture-only")
	c, err := client.New(server.URL, "fixture-only")
	if err != nil {
		t.Fatal(err)
	}
	resource.UnitTest(t, serviceAlertChannelLifecycle(t, c, fService, fTeam, fOtherTeam))
}

func serviceAlertChannelLifecycle(t *testing.T, c *client.Client, service, first, second string) resource.TestCase {
	t.Helper()
	const addr = "onpager_service_alert_channel.test"
	config := func(channel string) string {
		return routingAccHeader + fmt.Sprintf(`
resource "onpager_service_alert_channel" "test" {
 service_id = %q
 team_channel_id = %q
}
`, service, channel)
	}
	var id string
	check := func(channel string, revision int, newBinding bool) resource.TestCheckFunc {
		return resource.ComposeTestCheckFunc(
			resource.TestCheckResourceAttr(addr, "team_channel_id", channel),
			resource.TestCheckResourceAttr(addr, "revision", fmt.Sprint(revision)),
			func(s *terraform.State) error {
				got := s.RootModule().Resources[addr].Primary.ID
				if got == "" || got == channel || (id != got) != newBinding {
					return fmt.Errorf("unexpected binding UUID %q after %q", got, id)
				}
				id = got
				return nil
			})
	}
	return resource.TestCase{
		ProtoV6ProviderFactories: routingAccFactories(),
		CheckDestroy: func(*terraform.State) error {
			if id == "" {
				return nil
			}
			if _, err := c.GetServiceAlertChannel(t.Context(), service, id); !client.IsNotFound(err) {
				return fmt.Errorf("binding still present or unreadable after destroy: %v", err)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{Config: config(first), Check: check(first, 1, true)},
			{ResourceName: addr, ImportState: true, ImportStateVerify: true, ImportStateIdFunc: func(*terraform.State) (string, error) { return service + "/" + id, nil }},
			{Config: config(first), PlanOnly: true},
			{Config: config(second), Check: check(second, 2, false)},
			{Config: config(second), PreConfig: func() {
				key := fmt.Sprintf("ea78fd3e-1908-42f3-a127-%012x", rand.Uint64N(1<<48))
				if _, err := c.UpdateServiceAlertChannel(t.Context(), service, id, first, 2, key); err != nil {
					t.Fatal(err)
				}
				var api *client.APIError
				if err := c.DeleteServiceAlertChannel(t.Context(), service, id, 2); !errors.As(err, &api) || api.StatusCode != 412 {
					t.Fatalf("stale deletion must fail with HTTP 412, got %v", err)
				}
			}, Check: check(second, 4, false)},
			{Config: config(second), PreConfig: func() {
				if err := c.DeleteServiceAlertChannel(t.Context(), service, id, 4); err != nil {
					t.Fatal(err)
				}
			}, Check: check(second, 1, true)},
			{Config: config(second), PlanOnly: true},
		},
	}
}
