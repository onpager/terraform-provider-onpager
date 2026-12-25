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
)

func TestProductionCalendarYearLifecycle(t *testing.T) {
	binary, err := exec.LookPath("terraform")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TF_ACC_TERRAFORM_PATH", binary)
	t.Setenv("TF_ACC_PROVIDER_NAMESPACE", "onpager")
	var mu sync.Mutex
	var writes []string
	rev := 17
	manual := false
	days := "[]"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.RequestURI() != "/v1/production-calendars/2028/configuration?country=RU" {
			t.Errorf("wrong route %s", r.URL)
			w.WriteHeader(404)
			return
		}
		if r.Method == "GET" {
			w.Header().Set("ETag", fmt.Sprintf(`"%d"`, rev))
			fmt.Fprintf(w, `{"country_code":"RU","year":2028,"revision":%d,"has_source":true,"has_manual":%t,"weekend_days":[6,7],"source_days":[{"date":"2028-02-29","kind":"working"}],"manual_days":%s}`, rev, manual, days)
			return
		}
		writes = append(writes, r.Method)
		if (r.Method == "POST" && (manual || r.Header.Get("If-Match") != "")) || (r.Method != "POST" && (!manual || r.Header.Get("If-Match") != fmt.Sprintf(`"%d"`, rev))) {
			t.Error("lost create-only or year CAS")
			w.WriteHeader(412)
			return
		}
		rev++
		if r.Method == "DELETE" {
			manual = false
			w.WriteHeader(204)
			return
		}
		var body map[string]json.RawMessage
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 2 || string(body["weekend_days"]) != "[6,7]" {
			t.Errorf("invalid manual body %s", body)
			w.WriteHeader(422)
			return
		}
		days = string(body["manual_days"])
		if r.Method == "POST" && days != `[{"date":"2028-02-29","kind":"shortened"}]` || r.Method == "PUT" && days != "[]" {
			t.Errorf("manual dates: %s", days)
		}
		manual = true
		w.Header().Set("ETag", fmt.Sprintf(`"%d"`, rev))
		if r.Method == "POST" {
			w.WriteHeader(201)
		}
		fmt.Fprintf(w, `{"revision":%d}`, rev)
	}))
	defer server.Close()
	config := func(days string) string {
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
resource "onpager_production_calendar_year" "example" {
 country_code="RU"
 year=2028
 weekend_days=[7,6]
 manual_days=%s
}
`, server.URL, days)
	}
	const addr = "onpager_production_calendar_year.example"
	full, empty := config(`{"2028-02-29"="shortened"}`), config("{}")
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: routingAccFactories(), CheckDestroy: func(*terraform.State) error {
		mu.Lock()
		defer mu.Unlock()
		if manual || fmt.Sprint(writes) != "[POST PUT DELETE]" {
			return fmt.Errorf("unexpected manual year operations %v", writes)
		}
		return nil
	}, Steps: []resource.TestStep{
		{Config: full, Check: resource.ComposeTestCheckFunc(resource.TestCheckResourceAttr(addr, "id", "RU/2028"), resource.TestCheckResourceAttr(addr, "source_days.2028-02-29", "working"), resource.TestCheckResourceAttr(addr, "manual_days.2028-02-29", "shortened"))},
		{ResourceName: addr, ImportState: true, ImportStateVerify: true},
		{Config: full, PlanOnly: true},
		{Config: empty, Check: resource.TestCheckResourceAttr(addr, "manual_days.%", "0")},
		{ResourceName: addr, ImportState: true, ImportStateVerify: true},
		{Config: empty, PlanOnly: true},
	}})
}
