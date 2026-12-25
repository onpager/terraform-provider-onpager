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
)

func TestIntegrationTerraformSourceOptions(t *testing.T) {
	binary, err := exec.LookPath("terraform")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TF_ACC_TERRAFORM_PATH", binary)
	t.Setenv("TF_ACC_PROVIDER_NAMESPACE", "onpager")
	var mu sync.Mutex
	record := map[string]any{"id": fTeam, "source_kind": "sentry", "enabled": true, "webhook_path": "/hook", "sentry_secret_set": true, "link_rules": []any{map[string]any{"key": "source", "fields": []string{"source"}, "title": "Source", "title_en": "Open", "placement": "card"}}}
	rev := 1
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == "DELETE" {
			w.WriteHeader(204)
			return
		}
		if r.Method == "POST" || r.Method == "PATCH" {
			var in map[string]any
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Error(err)
			}
			if r.Method == "POST" {
				if _, ok := in["link_rules"]; ok || in["sentry_client_secret"] != "fixture-only" {
					t.Error("lost Sentry credential or overrode link defaults")
				}
			} else {
				if _, ok := in["sentry_client_secret"]; ok {
					t.Error("replayed unchanged Sentry secret")
				}
				if r.Header.Get("If-Match") != fmt.Sprintf(`"%d"`, rev) {
					t.Error("wrong source revision")
				}
				rev++
				if rev == 2 && (len(in) != 1 || in["name"] != "Renamed") {
					t.Error("rename must leave source options unchanged")
				}
				if rev == 3 && (fmt.Sprint(in["sentry_tag_keys"]) != "[]" || fmt.Sprint(in["link_rules"]) != "[]") {
					t.Error("cleared options must be explicit empty arrays")
				}
			}
			for _, k := range []string{"name", "sentry_tag_keys", "link_rules"} {
				if v, ok := in[k]; ok {
					record[k] = v
				}
			}
			record["revision"] = rev
			if r.Method == "PATCH" {
				fmt.Fprintf(w, `{"id":%q,"revision":%d}`, fTeam, rev)
				return
			}
			w.WriteHeader(201)
		}
		json.NewEncoder(w).Encode(record)
	}))
	defer server.Close()
	config := func(name, settings string) string {
		return fmt.Sprintf(`
 terraform {
  required_providers {
   onpager={source="onpager/onpager"}
  }
 }
 provider "onpager" {
  endpoint=%q
  token="fixture-only"
 }
 resource "onpager_integration" "test" {
  name=%q
  source_kind="sentry"
  sentry_client_secret="fixture-only"
  %s
 }
 `, server.URL, name, settings)
	}
	const addr = "onpager_integration.test"
	base := config("Test", `sentry_tag_keys=["component"]`)
	renamed := config("Renamed", `sentry_tag_keys=["component"]`)
	cleared := config("Renamed", "sentry_tag_keys=[]\nlink_rules=[]")
	custom := config("Renamed", `link_rules=[{key="source",fields=["source"],title="View",placement="menu"}]`)
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: routingAccFactories(), Steps: []resource.TestStep{
		{Config: base, Check: resource.ComposeTestCheckFunc(resource.TestCheckResourceAttr(addr, "link_rules.0.title_en", "Open"), resource.TestCheckResourceAttr(addr, "sentry_secret_set", "true"), resource.TestCheckNoResourceAttr(addr, "token"))},
		{Config: base, PlanOnly: true},
		{Config: renamed, Check: resource.TestCheckResourceAttr(addr, "sentry_client_secret", "fixture-only")},
		{Config: cleared, Check: resource.TestCheckResourceAttr(addr, "link_rules.#", "0")},
		{Config: custom, Check: resource.TestCheckResourceAttr(addr, "link_rules.0.title", "View")},
		{Config: custom, PlanOnly: true},
		{ResourceName: addr, ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"sentry_client_secret"}},
	}})
}
