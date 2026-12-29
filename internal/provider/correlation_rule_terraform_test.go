package provider_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"regexp"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

func TestCorrelationRuleTerraformLifecycle(t *testing.T) {
	binary, err := exec.LookPath("terraform")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TF_ACC_TERRAFORM_PATH", binary)
	t.Setenv("TF_ACC_PROVIDER_NAMESPACE", "onpager")
	var mu sync.Mutex
	var rule client.CorrelationRule
	var writes int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path, match := "/v1/correlation-rules", ""
		if q.Method != "POST" {
			path += "/" + fTeam
		}
		if q.Method == "PATCH" || q.Method == "DELETE" {
			match = fmt.Sprintf(`"%d"`, rule.Revision)
		}
		if q.URL.RequestURI() != path || q.Header.Get("If-Match") != match {
			t.Errorf("unexpected request %s %s If-Match=%q", q.Method, q.URL, q.Header.Get("If-Match"))
			w.WriteHeader(412)
			return
		}
		switch q.Method {
		case "GET":
		case "PATCH", "POST":
			var in client.CorrelationRuleInput
			if err := json.NewDecoder(q.Body).Decode(&in); err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			rule.CorrelationRuleInput = in
			rule.ID = fTeam
			rule.Revision++
			writes++
		case "DELETE":
			rule = client.CorrelationRule{}
			writes++
			w.WriteHeader(204)
			return
		default:
			t.Errorf("unexpected %s", q.Method)
			w.WriteHeader(405)
			return
		}
		w.Header().Set("ETag", fmt.Sprintf(`"%d"`, rule.Revision))
		if q.Method == "POST" {
			w.WriteHeader(201)
		}
		json.NewEncoder(w).Encode(rule)
	}))
	t.Cleanup(server.Close)
	const addr = "onpager_correlation_rule.fixture"
	config := func(attrs string) string {
		return fmt.Sprintf(`
terraform {
 required_providers {
  onpager = { source = "onpager/onpager" }
 }
}
provider "onpager" {
 endpoint = %q
 token = "fixture-only"
}
resource "onpager_correlation_rule" "fixture" {
 name = "By host"
 expression = "false"
 window_minutes = 15
 %s
}
`, server.URL, attrs)
	}
	global := config(`
 all_integrations = true
 fields = [" zone/name ", "db.id"]
 grouping_enabled = null
`)
	team := config(fmt.Sprintf(`
 team_id = %q
 all_integrations = false
 integration_ids = [%q, %q]
 include_service = true
 enabled = false
 grouping_enabled = true
 grouping_max_minutes = 60
 grouping_priority = 9
`, fService, fOtherTeam, fService))
	check := func(k, val string) resource.TestCheckFunc { return resource.TestCheckResourceAttr(addr, k, val) }
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: routingAccFactories(),
		CheckDestroy: func(*terraform.State) error {
			mu.Lock()
			defer mu.Unlock()
			if rule.ID != "" || writes != 5 {
				return fmt.Errorf("destroy left rule %q or unexpected write count %d", rule.ID, writes)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{Config: config("all_integrations = true\n fields = [\"host\"]\n grouping_max_minutes = 60"), PlanOnly: true, ExpectError: regexp.MustCompile("grouping_max_minutes")},
			{Config: global, Check: resource.ComposeTestCheckFunc(check("id", fTeam), check("enabled", "true"), check("fields.0", " zone/name "), check("fields.1", "db.id"), check("include_service", "false"), check("integration_ids.#", "0"), check("grouping_enabled", "false"), check("grouping_max_minutes", "0"), check("grouping_priority", "0"), check("revision", "1"))},
			{Config: global, PlanOnly: true},
			{Config: team, Check: resource.ComposeTestCheckFunc(check("team_id", fService), check("integration_ids.0", fOtherTeam), check("enabled", "false"), check("fields.#", "0"), check("grouping_max_minutes", "60"), check("revision", "2"))},
			{ResourceName: addr, ImportState: true, ImportStateVerify: true},
			{Config: team, PlanOnly: true},
			{Config: global, Check: resource.ComposeTestCheckFunc(resource.TestCheckNoResourceAttr(addr, "team_id"), check("grouping_max_minutes", "0"), check("revision", "3"))},
			{Config: global, PreConfig: func() {
				mu.Lock()
				defer mu.Unlock()
				rule.Revision++
				rule.Fields = []string{"db.id", " zone/name "}
			}, Check: resource.ComposeTestCheckFunc(check("fields.0", " zone/name "), check("revision", "5"))},
			{ResourceName: addr, ImportState: true, ImportStateVerify: true},
			{Config: global, PlanOnly: true},
		},
	})
}
