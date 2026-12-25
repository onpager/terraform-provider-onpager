package provider_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/onpager/terraform-provider-onpager/internal/client"
	onpager "github.com/onpager/terraform-provider-onpager/internal/provider"
)

func TestOutgoingWebhookPlanRequestIDRemainsUnknownUntilApply(t *testing.T) {
	for _, explicitUnknown := range []bool{false, true} {
		t.Run(fmt.Sprint(explicitUnknown), func(t *testing.T) {
			r := onpager.NewOutgoingWebhookResource()
			s := configuredResource(t, r, func(http.ResponseWriter, *http.Request) { t.Fatal("planning made an API call") })
			values := outgoingValues("")
			values["request_id"] = types.StringNull()
			if explicitUnknown {
				values["request_id"] = types.StringUnknown()
			}
			config := valueState(t, s, values)
			values["request_id"] = types.StringUnknown()
			proposed := valueState(t, s, values)
			nullState := proposed
			nullState.RemoveResource(t.Context())
			for range 2 {
				resp := frameworkresource.ModifyPlanResponse{Plan: tfsdk.Plan{Schema: s, Raw: proposed.Raw}}
				r.(frameworkresource.ResourceWithModifyPlan).ModifyPlan(t.Context(), frameworkresource.ModifyPlanRequest{Config: tfsdk.Config{Schema: s, Raw: config.Raw}, State: nullState, Plan: resp.Plan}, &resp)
				var key types.String
				resp.Plan.GetAttribute(t.Context(), path.Root("request_id"), &key)
				if resp.Diagnostics.HasError() || !key.IsUnknown() {
					t.Fatalf("repeated fresh planning resolved a create key: %v", resp.Diagnostics)
				}
			}
		})
	}
}

// Exercise Terraform's actual plan/apply protocol against an in-process HTTP
// fixture. No OnPager, credentials, downloads or destination requests are used.
func TestOutgoingWebhookTerraformReplacementRequestIDs(t *testing.T) {
	for _, teamScope := range []bool{false, true} {
		t.Run(fmt.Sprint(teamScope), func(t *testing.T) {
			fixture := newOutgoingPlanningFixture(t)
			name := "onpager_outgoing_webhook.test"
			if teamScope {
				name = "onpager_team_outgoing_webhook.test"
			}
			config := func(purpose, display, owner string) string {
				team := ""
				if teamScope {
					team = fmt.Sprintf("team_id = %q", owner)
				}
				return fixture.header + fmt.Sprintf(`
resource %q "test" {
 %s
 purpose = %q
 display_name = %q
 enabled = false
 request = { endpoint = "http://passive.invalid/hook", body_template = "{}" }
}
`, strings.Split(name, ".")[0], team, purpose, display)
			}
			var previousID, previousKey, previousChannel string
			check := func(replaced bool) resource.TestCheckFunc {
				return func(state *terraform.State) error {
					row := state.RootModule().Resources[name]
					id, key := row.Primary.ID, row.Primary.Attributes["request_id"]
					channel := row.Primary.Attributes["channel_id"]
					if channel == "" || channel == id {
						return fmt.Errorf("delivery channel missing or conflated with the definition")
					}
					if previousID != "" {
						if replaced == (channel == previousChannel) {
							return fmt.Errorf("channel identity changed inconsistently with replacement")
						}

						if replaced && (id == previousID || key == previousKey) {
							return fmt.Errorf("replacement reused the old identity/idempotency key")
						}
						if !replaced && (id != previousID || key != previousKey) {
							return fmt.Errorf("ordinary update changed identity/idempotency key")
						}
					}
					previousID, previousKey, previousChannel = id, key, channel
					return nil
				}
			}
			steps := []resource.TestStep{
				{Config: config("notification", "Initial", fTeam), Check: check(false)},
				{Config: config("notification", "Updated", fTeam), Check: check(false)},
				{Config: config("escalation", "Updated", fTeam), Check: check(true)},
				{Config: config("escalation", "Updated", fTeam), Taint: []string{name}, Check: check(true)},
			}
			if teamScope {
				steps = append(steps, resource.TestStep{Config: config("escalation", "Updated", fOtherTeam), Check: check(true)})
			}
			owner := fTeam
			if teamScope {
				owner = fOtherTeam
			}
			steps = append(steps, resource.TestStep{Config: config("escalation", "Updated", owner), PlanOnly: true})
			resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: routingAccFactories(), Steps: steps})
			fixture.mu.Lock()
			defer fixture.mu.Unlock()
			expected := 3
			if teamScope {
				expected = 4
			}
			if len(fixture.keys) != expected {
				t.Fatalf("creates=%d, want %d", len(fixture.keys), expected)
			}
		})
	}
}

func TestOutgoingWebhookTerraformDependentRequestID(t *testing.T) {
	fixture := newOutgoingPlanningFixture(t)
	config := fixture.header + fmt.Sprintf(`
resource "terraform_data" "request" { input = %q }
resource "onpager_outgoing_webhook" "test" {
 request_id = terraform_data.request.output
 purpose = "notification"
 display_name = "Explicit dependent key"
 enabled = false
 request = { endpoint = "http://passive.invalid/hook", body_template = "{}" }
}
`, fOtherTeam)
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: routingAccFactories(), Steps: []resource.TestStep{{Config: config, Check: resource.TestCheckResourceAttr("onpager_outgoing_webhook.test", "request_id", fOtherTeam)}, {Config: config, PlanOnly: true}}})
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if len(fixture.keys) != 1 || !fixture.keys[fOtherTeam] {
		t.Fatal("explicit dependency key was replaced")
	}
}

type outgoingPlanningRecord struct {
	owner    string
	input    client.OutgoingWebhookInput
	revision int
}
type outgoingPlanningFixture struct {
	mux     http.ServeMux
	mu      sync.Mutex
	keys    map[string]bool
	records map[string]*outgoingPlanningRecord
	header  string
}

func newOutgoingPlanningFixture(t *testing.T) *outgoingPlanningFixture {
	t.Helper()
	terraformPath, e := exec.LookPath("terraform")
	if e != nil {
		t.Fatal("installed Terraform CLI is required for outgoing-webhook planning tests")
	}
	t.Setenv("TF_ACC_TERRAFORM_PATH", terraformPath)
	t.Setenv("TF_ACC_PROVIDER_NAMESPACE", "onpager")
	fixture := &outgoingPlanningFixture{keys: map[string]bool{}, records: map[string]*outgoingPlanningRecord{}}
	fixture.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		route := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		owner, id := "", ""
		if len(route) >= 3 && route[1] == "teams" {
			owner = route[2]
			route = append([]string{route[0]}, route[3:]...)
		}
		if len(route) < 2 || route[0] != "v1" || route[1] != "outgoing-webhooks" {
			t.Errorf("unexpected fixture request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		if len(route) == 3 {
			id = route[2]
		}
		if r.Method == "POST" && id == "" {
			var body struct {
				client.OutgoingWebhookInput
				RequestID string `json:"request_id"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil {
				t.Error("invalid create body")
				w.WriteHeader(422)
				return
			}
			if fixture.keys[body.RequestID] {
				w.WriteHeader(409)
				fmt.Fprint(w, `{"error":{"code":"webhook_conflict"}}`)
				return
			}
			fixture.keys[body.RequestID] = true
			id = fmt.Sprintf("%08x-1111-4111-8111-111111111111", len(fixture.keys))
			fixture.records[id] = &outgoingPlanningRecord{owner: owner, input: body.OutgoingWebhookInput, revision: 1}
		}
		record := fixture.records[id]
		if record == nil || record.owner != owner {
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error":{"code":"not_found"}}`)
			return
		}
		if r.Method == "PUT" || r.Method == "DELETE" {
			if r.Header.Get("If-Match") != fmt.Sprintf(`"%d"`, record.revision) {
				w.WriteHeader(412)
				return
			}
			if r.Method == "DELETE" {
				record.input.Enabled = false
			} else {
				if json.NewDecoder(r.Body).Decode(&record.input) != nil {
					t.Error("invalid update body")
					w.WriteHeader(422)
					return
				}
			}
			record.revision++
		}
		view := client.OutgoingWebhook{ID: id, ChannelID: strings.Replace(id, "-1111-", "-2222-", 1), Purpose: record.input.Purpose, DisplayName: record.input.DisplayName, Enabled: record.input.Enabled, ETag: fmt.Sprintf(`"%d"`, record.revision), Request: record.input.Request, RecipientFields: record.input.RecipientFields, Secrets: []client.OutgoingWebhookSecret{}, RuntimeStatus: "disabled"}
		if owner != "" {
			view.Scope.TeamID = &owner
		}
		w.Header().Set("ETag", view.ETag)
		json.NewEncoder(w).Encode(view)
	})
	server := httptest.NewServer(&fixture.mux)
	t.Cleanup(server.Close)
	fixture.header = fmt.Sprintf(`
terraform {
 required_providers {
  onpager = { source = "onpager/onpager" }
 }
}
provider "onpager" {
 endpoint = %q
 token = "fixture-only"
}
`, server.URL)
	return fixture
}

func TestOutgoingWebhookChannelFeedsNotificationDefaults(t *testing.T) {
	fixture := newOutgoingPlanningFixture(t)
	const channelID = "00000001-2222-4111-8111-111111111111"
	current := client.UserNotificationDefaults{UserNotificationDefaultsInput: client.EmptyUserNotificationDefaults()}
	fixture.mux.HandleFunc("/v1/settings/user-notification-defaults", func(w http.ResponseWriter, r *http.Request) {
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		switch r.Method {
		case http.MethodGet:
		case http.MethodPut:
			var in client.UserNotificationDefaultsInput
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			if !in.IsEmpty() && (len(in.Contacts) != 1 || in.Contacts[0].ChannelID != channelID) {
				t.Error("template must use the delivery channel UUID")
				w.WriteHeader(422)
				return
			}
			current.UserNotificationDefaultsInput = in
			current.Revision++
		default:
			t.Error("unexpected notification defaults method", r.Method)
			w.WriteHeader(405)
			return
		}
		_ = json.NewEncoder(w).Encode(current)
	})
	config := fixture.header + fmt.Sprintf(`
resource "onpager_outgoing_webhook" "test" {
  purpose = "notification"
  display_name = "Alert receiver"
  enabled = true
  request = { endpoint = "https://receiver.invalid", body_template = "{}" }
}
resource "onpager_user_notification_defaults" "test" {
  enabled = true
  contacts = [{ id = %q, channel_id = onpager_outgoing_webhook.test.channel_id, display_name = "Webhook" }]
  policies = {
    default = { configured = false, steps = [] }
    important = { configured = false, steps = [] }
    disaster = { configured = true, steps = [{ kind = "notify", contact_id = %q }] }
  }
}
`, fTeam, fTeam)
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: routingAccFactories(), Steps: []resource.TestStep{
		{Config: config, Check: resource.TestCheckResourceAttr(notificationDefaultsAddress, "contacts.0.channel_id", channelID)},
		{Config: config, PlanOnly: true},
		{Config: strings.Replace(config, "Alert receiver", "Renamed receiver", 1), Check: resource.TestCheckResourceAttr(notificationDefaultsAddress, "revision", "1")},
	}})
}
