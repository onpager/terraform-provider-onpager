package provider_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

func TestAccTimeSettings(t *testing.T) {
	if os.Getenv("ONPAGER_ACC_TIME_SETTINGS_DISPOSABLE") != "1" {
		t.Skip("tenant time zone changes require ONPAGER_ACC_TIME_SETTINGS_DISPOSABLE=1 and an unconfigured disposable tenant")
	}
	c, _ := routingAccSetup(t)
	resource.Test(t, timeSettingsCase(t, c))
}

func timeSettingsCase(t *testing.T, c *client.Client) resource.TestCase {
	t.Helper()
	initial, err := c.GetTimeSettings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if initial.Configured || initial.DefaultTimeZone != "UTC" {
		t.Fatal("refusing to overwrite an existing tenant time zone, including explicit UTC")
	}
	const addr = "onpager_time_settings.test"
	config := func(zone string) string {
		return routingAccHeader + fmt.Sprintf(`
resource "onpager_time_settings" "test" {
  default_time_zone = %q
}
`, zone)
	}
	utc, berlin := config("UTC"), config("Europe/Berlin")
	owned := initial.Revision
	check := func(zone string) resource.TestCheckFunc {
		return resource.ComposeTestCheckFunc(
			resource.TestCheckResourceAttr(addr, "id", "tenant"),
			resource.TestCheckResourceAttr(addr, "default_time_zone", zone),
			func(s *terraform.State) error {
				current, err := c.GetTimeSettings(t.Context())
				if err != nil {
					return err
				}
				if !current.Configured || current.DefaultTimeZone != zone || current.Revision <= owned ||
					s.RootModule().Resources[addr].Primary.Attributes["revision"] != strconv.FormatInt(current.Revision, 10) {
					return fmt.Errorf("time zone declaration or saved revision mismatch: %+v", current)
				}
				owned = current.Revision
				return nil
			},
		)
	}
	return resource.TestCase{
		ProtoV6ProviderFactories: routingAccFactories(),
		CheckDestroy: func(*terraform.State) error {
			after, err := c.GetTimeSettings(t.Context())
			if err != nil {
				return err
			}
			if after.Configured || after.DefaultTimeZone != "UTC" || after.Revision <= owned {
				return fmt.Errorf("destroy did not reset the tenant to inherited UTC: %+v", after)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{Config: utc, Check: check("UTC")},
			{ResourceName: addr, ImportState: true, ImportStateId: "tenant", ImportStateVerify: true},
			{Config: utc, PlanOnly: true},
			{Config: berlin, Check: check("Europe/Berlin")},
			{Config: berlin, PlanOnly: true},
			{PreConfig: func() {
				// An intervening replacement invalidates the original ETag.
				err := c.DeleteTimeSettings(t.Context(), initial.Revision)
				var api *client.APIError
				if !errors.As(err, &api) || api.StatusCode != 412 {
					t.Fatalf("expected stale reset to return 412, got %v", err)
				}
				drift, err := c.ReplaceTimeSettings(t.Context(), owned, "Asia/Kathmandu")
				if err != nil {
					t.Fatal(err)
				}
				owned = drift.Revision
			}, Config: berlin, Check: check("Europe/Berlin")},
			{PreConfig: func() {
				if err := c.DeleteTimeSettings(t.Context(), owned); err != nil {
					t.Fatal(err)
				}
			}, Config: berlin, Check: check("Europe/Berlin")},
			{Config: berlin, PlanOnly: true},
		},
	}
}

func TestTimeSettingsTerraformLifecycle(t *testing.T) {
	binary, err := exec.LookPath("terraform")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TF_ACC_TERRAFORM_PATH", binary)
	t.Setenv("TF_ACC_PROVIDER_NAMESPACE", "onpager")
	var mu sync.Mutex
	configured, zone, revision := false, "UTC", 19
	var writes []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.RequestURI() != "/v1/settings/time/configuration" {
			t.Errorf("unexpected route %s", r.URL)
			w.WriteHeader(404)
			return
		}
		tag := fmt.Sprintf(`"%d"`, revision)
		switch r.Method {
		case "GET":
			w.Header().Set("ETag", tag)
			fmt.Fprintf(w, `{"configured":%t,"default_time_zone":%q,"revision":%d}`, configured, zone, revision)
			return
		case "POST":
			if configured || r.Header.Get("If-Match") != "" {
				w.WriteHeader(409)
				return
			}
		case "PUT", "DELETE":
			if !configured || r.Header.Get("If-Match") != tag {
				w.WriteHeader(412)
				return
			}
		default:
			w.WriteHeader(405)
			return
		}
		writes = append(writes, r.Method)
		revision++
		if r.Method == "DELETE" {
			configured, zone = false, "UTC"
			w.WriteHeader(204)
			return
		}
		var input map[string]string
		if json.NewDecoder(r.Body).Decode(&input) != nil || len(input) != 1 || input["default_time_zone"] == "" {
			w.WriteHeader(400)
			return
		}
		configured, zone = true, input["default_time_zone"]
		w.Header().Set("ETag", fmt.Sprintf(`"%d"`, revision))
		if r.Method == "POST" {
			w.WriteHeader(201)
		}
		fmt.Fprintf(w, `{"revision":%d}`, revision)
	}))
	defer server.Close()
	t.Setenv("ONPAGER_ENDPOINT", server.URL)
	t.Setenv("ONPAGER_TOKEN", "fixture-only")
	c, err := client.New(server.URL, "fixture-only")
	if err != nil {
		t.Fatal(err)
	}
	resource.UnitTest(t, timeSettingsCase(t, c))
	mu.Lock()
	defer mu.Unlock()
	if fmt.Sprint(writes) != "[POST PUT PUT PUT DELETE POST DELETE]" {
		t.Errorf("unexpected changes during lifecycle: %v", writes)
	}
}
