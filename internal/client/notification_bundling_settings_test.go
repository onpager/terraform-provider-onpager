package client_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/onpager/terraform-provider-onpager/internal/client"
)

const bundlingResponse = `{"enabled":true,"bot_threshold":8,"bot_window_seconds":45,"voice_window_seconds":180,"bot_repeat_seconds":45,"voice_repeat_seconds":86400,"max_rows":10}`

func TestNotificationBundlingSettingsUnversionedHTTP(t *testing.T) {
	requests := 0
	c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		body, err := io.ReadAll(r.Body)
		if err != nil || r.URL.RequestURI() != "/v1/settings/notification-bundling" || r.Header.Get("If-Match") != "" {
			t.Error("unexpected route or write precondition", err)
		}
		switch requests {
		case 1:
			if r.Method != "GET" || len(body) != 0 {
				t.Error("expected a direct GET without a payload")
			}
			fmt.Fprint(w, bundlingResponse)
		case 2:
			if r.Method != "PATCH" || string(body) != `{"enabled":false}` {
				t.Errorf("disable must be an explicit, sparse PATCH, got %s %s", r.Method, body)
			}
			fmt.Fprint(w, strings.Replace(bundlingResponse, "true", "false", 1))
		default:
			t.Error("unexpected request")
		}
	})
	want := client.NotificationBundlingSettings{
		Enabled: true, BotThreshold: 8, BotWindowSeconds: 45, VoiceWindowSeconds: 180,
		BotRepeatSeconds: 45, VoiceRepeatSeconds: 86400, MaxRows: 10,
	}
	if got, err := c.GetNotificationBundlingSettings(t.Context()); err != nil || got != want {
		t.Fatalf("read settings = %+v, %v", got, err)
	}
	want.Enabled = false
	got, committed, err := c.PatchNotificationBundlingSettings(t.Context(), client.NotificationBundlingSettingsPatch{Enabled: &want.Enabled})
	if err != nil || !committed || got != want || requests != 2 {
		t.Fatalf("disable = %+v, committed=%t, %v", got, committed, err)
	}
}

func TestNotificationBundlingSettingsRejectsIncompleteOrInvalidRead(t *testing.T) {
	for _, change := range [][2]string{
		{`"enabled":true,`, ""}, {`"enabled":true`, `"enabled":null`},
		{`"bot_threshold":8,`, `"split_by_severity":true,`},
		{`"bot_threshold":8`, `"bot_threshold":2`}, {`"bot_threshold":8`, `"bot_threshold":101`},
		{`"bot_window_seconds":45`, `"bot_window_seconds":0`}, {`"voice_window_seconds":180`, `"voice_window_seconds":3601`},
		{`"bot_repeat_seconds":45`, `"bot_repeat_seconds":44`}, {`"voice_repeat_seconds":86400`, `"voice_repeat_seconds":179`},
		{`"voice_repeat_seconds":86400`, `"voice_repeat_seconds":86401`}, {`"max_rows":10`, `"max_rows":11`},
	} {
		c := fixtureClient(t, func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, strings.Replace(bundlingResponse, change[0], change[1], 1))
		})
		if _, err := c.GetNotificationBundlingSettings(t.Context()); err == nil {
			t.Errorf("accepted malformed settings with %q replaced by %q", change[0], change[1])
		}
	}
}

func TestNotificationBundlingSettingsFailedPatch(t *testing.T) {
	disabled := false
	for _, status := range []int{200, 204, 403, 404, 422, 500} {
		requests := 0
		c := fixtureClient(t, func(w http.ResponseWriter, _ *http.Request) {
			requests++
			w.WriteHeader(status)
			if status == 200 {
				fmt.Fprint(w, bundlingResponse) // Response still reports enabled.
			} else if status != 204 {
				fmt.Fprint(w, `{"error":{"code":"invalid_request","message":"secret response data"}}`)
			}
		})
		_, committed, err := c.PatchNotificationBundlingSettings(t.Context(), client.NotificationBundlingSettingsPatch{Enabled: &disabled})
		if err == nil || strings.Contains(err.Error(), "secret response data") || requests != 1 || committed != (status < 300) {
			t.Errorf("unexpected result for HTTP %d, committed=%t, requests=%d", status, committed, requests)
		}
	}
}

func TestNotificationBundlingSettingsInvalidPatchDoesNotWrite(t *testing.T) {
	c := fixtureClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") })
	zero, window, short := int64(0), int64(60), int64(59)
	for _, patch := range []client.NotificationBundlingSettingsPatch{
		{MaxRows: &zero}, {BotThreshold: &zero},
		{BotWindowSeconds: &window, BotRepeatSeconds: &short},
		{VoiceWindowSeconds: &window, VoiceRepeatSeconds: &short},
	} {
		if _, committed, err := c.PatchNotificationBundlingSettings(t.Context(), patch); err == nil || committed {
			t.Error("invalid patch accepted")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.GetNotificationBundlingSettings(ctx); err != context.Canceled {
		t.Fatal("cancellation lost", err)
	}
}
