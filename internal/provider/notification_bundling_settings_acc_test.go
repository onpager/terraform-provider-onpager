package provider_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

const bundlingAddress = "onpager_notification_bundling_settings.test"

var bundlingDefaults = client.NotificationBundlingSettings{
	Enabled: false, BotThreshold: 6, BotWindowSeconds: 30, VoiceWindowSeconds: 120,
	BotRepeatSeconds: 900, VoiceRepeatSeconds: 900, MaxRows: 5,
}

func TestAccNotificationBundlingSettings(t *testing.T) {
	if os.Getenv("ONPAGER_ACC_NOTIFICATION_BUNDLING_DISPOSABLE") != "1" {
		t.Skip("requires ONPAGER_ACC_NOTIFICATION_BUNDLING_DISPOSABLE=1 and a disposable tenant with bundling disabled and all numeric defaults")
	}
	c, _ := routingAccSetup(t)
	initial, err := c.GetNotificationBundlingSettings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if initial != bundlingDefaults {
		t.Fatal("refusing to change enabled or nondefault notification bundling settings")
	}
	resource.Test(t, notificationBundlingLifecycle(t, c, true))
}

func TestNotificationBundlingSettingsTerraformLifecycle(t *testing.T) {
	binary, err := exec.LookPath("terraform")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TF_ACC_TERRAFORM_PATH", binary)
	t.Setenv("TF_ACC_PROVIDER_NAMESPACE", "onpager")
	var mu sync.Mutex
	saved := bundlingDefaults
	var writes []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.RequestURI() != "/v1/settings/notification-bundling" || r.Header.Get("If-Match") != "" {
			t.Error("unexpected route or precondition")
		}
		switch r.Method {
		case "GET":
		case "PATCH":
			var fields map[string]json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&fields); err != nil {
				t.Error(err)
			}
			writes = append(writes, strings.Join(slices.Sorted(maps.Keys(fields)), ","))
			body, _ := json.Marshal(fields)
			if err := json.Unmarshal(body, &saved); err != nil {
				t.Error(err)
			}
		default:
			t.Error("unexpected operation", r.Method)
			w.WriteHeader(405)
			return
		}
		_ = json.NewEncoder(w).Encode(saved)
	}))
	t.Cleanup(server.Close)
	t.Setenv("ONPAGER_ENDPOINT", server.URL)
	t.Setenv("ONPAGER_TOKEN", "fixture-only")
	c, err := client.New(server.URL, "fixture-only")
	if err != nil {
		t.Fatal(err)
	}
	resource.UnitTest(t, notificationBundlingLifecycle(t, c, false))
	mu.Lock()
	defer mu.Unlock()
	want := []string{
		"bot_repeat_seconds,bot_threshold,bot_window_seconds,max_rows,voice_repeat_seconds,voice_window_seconds",
		"bot_threshold,enabled",
		"bot_threshold", // external drift
		"bot_threshold", // reconciliation
		"enabled",       // destroy
	}
	if !slices.Equal(writes, want) {
		t.Errorf("unexpected PATCH fields, got %q, want %q", writes, want)
	}
}

func notificationBundlingLifecycle(t *testing.T, c *client.Client, live bool) resource.TestCase {
	t.Helper()
	// A unique repeat interval distinguishes the test snapshots during cleanup.
	first := client.NotificationBundlingSettings{
		Enabled: false, BotThreshold: 8, BotWindowSeconds: 45, VoiceWindowSeconds: 180,
		BotRepeatSeconds: 1000 + rand.Int64N(80000), VoiceRepeatSeconds: 1800, MaxRows: 7,
	}
	active := first
	active.Enabled, active.BotThreshold = true, 6
	drift := active
	drift.BotThreshold = 7
	retired := active
	retired.Enabled = false
	if live {
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			current, err := c.GetNotificationBundlingSettings(ctx)
			if err != nil {
				t.Errorf("read bundling settings during cleanup: %v", err)
				return
			}
			if current == bundlingDefaults {
				return
			}
			disabledDrift := drift
			disabledDrift.Enabled = false
			if current != first && current != active && current != drift && current != disabledDrift && current != retired {
				t.Error("refusing to reset foreign notification bundling settings")
				return
			}
			v := bundlingDefaults
			reset := client.NotificationBundlingSettingsPatch{
				BotWindowSeconds: &v.BotWindowSeconds, VoiceWindowSeconds: &v.VoiceWindowSeconds,
				BotRepeatSeconds: &v.BotRepeatSeconds, VoiceRepeatSeconds: &v.VoiceRepeatSeconds, MaxRows: &v.MaxRows,
			}
			if current.Enabled {
				reset.Enabled = &v.Enabled
			}
			if current.BotThreshold != v.BotThreshold {
				reset.BotThreshold = &v.BotThreshold
			}
			if restored, _, err := c.PatchNotificationBundlingSettings(ctx, reset); err != nil || restored != v {
				t.Errorf("could not reset the disposable notification bundling fixture: %v", err)
			}
		})
	}
	disabledConfig := routingAccHeader + fmt.Sprintf(`
resource "onpager_notification_bundling_settings" "test" {
 enabled = false
 bot_threshold = 8
 bot_window_seconds = 45
 voice_window_seconds = 180
 bot_repeat_seconds = %d
 voice_repeat_seconds = 1800
 max_rows = 7
}`, first.BotRepeatSeconds)
	activeConfig := routingAccHeader + `
resource "onpager_notification_bundling_settings" "test" {
 enabled = true
 bot_threshold = 6
 max_rows = null
}`
	check := func(want client.NotificationBundlingSettings) resource.TestCheckFunc {
		return func(*terraform.State) error {
			current, err := c.GetNotificationBundlingSettings(t.Context())
			if err != nil {
				return err
			}
			if current != want {
				return fmt.Errorf("notification bundling settings = %+v, want %+v", current, want)
			}
			return nil
		}
	}
	return resource.TestCase{
		ProtoV6ProviderFactories: routingAccFactories(),
		CheckDestroy:             check(retired),
		Steps: []resource.TestStep{
			{Config: disabledConfig, Check: check(first)},
			{ResourceName: bundlingAddress, ImportState: true, ImportStateId: "tenant", ImportStateVerify: true},
			{Config: disabledConfig, PlanOnly: true},
			{Config: activeConfig, Check: check(active)},
			{ResourceName: bundlingAddress, ImportState: true, ImportStateId: "tenant", ImportStateVerify: true},
			{Config: activeConfig, PlanOnly: true},
			{PreConfig: func() {
				if err := check(active)(nil); err != nil {
					t.Fatal(err)
				}
				patch := client.NotificationBundlingSettingsPatch{BotThreshold: &drift.BotThreshold}
				if got, _, err := c.PatchNotificationBundlingSettings(t.Context(), patch); err != nil || got != drift {
					t.Fatal("failed to change the owned bot threshold", err)
				}
			}, Config: activeConfig, Check: check(active)},
			{Config: activeConfig, PlanOnly: true},
		},
	}
}
