package provider_test

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	onpager "github.com/onpager/terraform-provider-onpager/internal/provider"
)

const bundlingDisabled = `{"enabled":false,"bot_threshold":8,"bot_window_seconds":45,"voice_window_seconds":180,"bot_repeat_seconds":600,"voice_repeat_seconds":1800,"max_rows":7}`

func bundlingValues(enabled bool) map[string]attr.Value {
	return map[string]attr.Value{
		"id": types.StringValue("tenant"), "enabled": types.BoolValue(enabled),
		"bot_threshold": types.Int64Value(8), "bot_window_seconds": types.Int64Value(45),
		"voice_window_seconds": types.Int64Value(180), "bot_repeat_seconds": types.Int64Value(600),
		"voice_repeat_seconds": types.Int64Value(1800), "max_rows": types.Int64Value(7),
	}
}

func TestNotificationBundlingSettingsRequiresImportWhenEnabled(t *testing.T) {
	r := onpager.NewNotificationBundlingSettingsResource()
	requests := 0
	s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
		requests++
		if q.Method != "GET" {
			t.Error("must not change unowned enabled settings")
		}
		fmt.Fprint(w, strings.Replace(bundlingDisabled, "false", "true", 1))
	})
	for _, enabled := range []bool{false, true} {
		p := valueState(t, s, bundlingValues(enabled))
		resp := resource.CreateResponse{State: tfsdk.State{Schema: s}}
		r.Create(t.Context(), resource.CreateRequest{Plan: tfsdk.Plan{Schema: s, Raw: p.Raw}}, &resp)
		if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Summary(), "import") {
			t.Fatal("enabled settings require import even for a matching plan", resp.Diagnostics)
		}
	}
	for _, id := range []string{"tenant", "TENANT", fTeam, ""} {
		values := bundlingValues(false)
		values["id"] = types.StringNull()
		resp := resource.ImportStateResponse{State: valueState(t, s, values)}
		r.(resource.ResourceWithImportState).ImportState(t.Context(), resource.ImportStateRequest{ID: id}, &resp)
		if resp.Diagnostics.HasError() != (id != "tenant") || id == "tenant" && !resp.State.Raw.Equal(valueState(t, s, bundlingValues(false)).Raw) {
			t.Errorf("unexpected import result for %q: %v", id, resp.Diagnostics)
		}
	}
	if requests != 2 {
		t.Errorf("expected only the two ownership reads, got %d requests", requests)
	}
}

func TestNotificationBundlingSettingsCreatePreservesDisabledControls(t *testing.T) {
	for _, change := range []bool{false, true} {
		t.Run(fmt.Sprint(change), func(t *testing.T) {
			r := onpager.NewNotificationBundlingSettingsResource()
			requests := 0
			s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
				requests++
				if requests == 1 && q.Method == "GET" {
					fmt.Fprint(w, bundlingDisabled)
					return
				}
				body, _ := io.ReadAll(q.Body)
				if !change || q.Method != "PATCH" || string(body) != `{"bot_threshold":9}` {
					t.Errorf("unexpected write: %s %s", q.Method, body)
				}
				fmt.Fprint(w, strings.Replace(bundlingDisabled, `"bot_threshold":8`, `"bot_threshold":9`, 1))
			})
			values := bundlingValues(false)
			values["id"] = types.StringUnknown()
			values["max_rows"] = types.Int64Null()
			values["voice_repeat_seconds"] = types.Int64Unknown()
			want := bundlingValues(false)
			count := 1
			if change {
				values["bot_threshold"] = types.Int64Value(9)
				want["bot_threshold"] = types.Int64Value(9)
				count++
			}
			p := valueState(t, s, values)
			resp := resource.CreateResponse{State: tfsdk.State{Schema: s}}
			r.Create(t.Context(), resource.CreateRequest{Plan: tfsdk.Plan{Schema: s, Raw: p.Raw}}, &resp)
			if resp.Diagnostics.HasError() || !resp.State.Raw.Equal(valueState(t, s, want).Raw) || requests != count {
				t.Fatalf("disabled settings lost or overwritten, requests=%d: %v", requests, resp.Diagnostics)
			}
		})
	}
}

func TestNotificationBundlingSettingsRejectsInvalidMergedIntervals(t *testing.T) {
	r := onpager.NewNotificationBundlingSettingsResource()
	s := configuredResource(t, r, func(http.ResponseWriter, *http.Request) { t.Error("invalid settings sent to Control") })
	for _, tc := range []struct {
		field string
		value int64
	}{
		{"bot_threshold", 2}, {"max_rows", 11}, {"voice_window_seconds", 0},
		{"bot_window_seconds", 601}, {"voice_repeat_seconds", 179}, {"bot_repeat_seconds", 86401},
	} {
		values := bundlingValues(false)
		values[tc.field] = types.Int64Value(tc.value)
		raw := valueState(t, s, values).Raw
		var validation resource.ValidateConfigResponse
		r.(resource.ResourceWithValidateConfig).ValidateConfig(t.Context(), resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: s, Raw: raw}}, &validation)
		if !validation.Diagnostics.HasError() {
			t.Errorf("accepted invalid %s during configuration", tc.field)
		}
		// At apply, the other interval can come from saved state.
		if tc.field == "bot_window_seconds" {
			values["bot_repeat_seconds"] = types.Int64Unknown()
		}
		if tc.field == "voice_repeat_seconds" {
			values["voice_window_seconds"] = types.Int64Null()
		}
		prior := valueState(t, s, bundlingValues(false))
		resp := resource.UpdateResponse{State: prior}
		r.Update(t.Context(), resource.UpdateRequest{State: prior, Plan: tfsdk.Plan{Schema: s, Raw: valueState(t, s, values).Raw}}, &resp)
		if !resp.Diagnostics.HasError() || !resp.State.Raw.Equal(prior.Raw) {
			t.Errorf("invalid %s changed prior state", tc.field)
		}
	}
}

func TestNotificationBundlingSettingsFailuresRetainState(t *testing.T) {
	for _, status := range []int{200, 403, 404, 422, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			r := onpager.NewNotificationBundlingSettingsResource()
			requests := 0
			s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
				requests++
				if q.Method == "PATCH" {
					body, _ := io.ReadAll(q.Body)
					if string(body) != `{"enabled":false}` {
						t.Errorf("unexpected disable body %s", body)
					}
				} else if q.Method != "GET" {
					t.Errorf("unexpected %s", q.Method)
				}
				w.WriteHeader(status)
				fmt.Fprint(w, `{"error":{"code":"not_found"}}`)
			})
			prior := valueState(t, s, bundlingValues(true))
			desired := valueState(t, s, bundlingValues(false))
			read := resource.ReadResponse{State: prior}
			r.Read(t.Context(), resource.ReadRequest{State: prior}, &read)
			if !read.Diagnostics.HasError() || !read.State.Raw.Equal(prior.Raw) {
				t.Error("read failure removed or changed state")
			}
			update := resource.UpdateResponse{State: prior}
			r.Update(t.Context(), resource.UpdateRequest{State: prior, Plan: tfsdk.Plan{Schema: s, Raw: desired.Raw}}, &update)
			want := prior
			if status == 200 {
				want = desired // Malformed committed receipt retains the submitted intent.
			}
			if !update.Diagnostics.HasError() || !update.State.Raw.Equal(want.Raw) {
				t.Error("update lost prior state or committed intent")
			}
			retire := resource.DeleteResponse{State: prior}
			r.Delete(t.Context(), resource.DeleteRequest{State: prior}, &retire)
			if !retire.Diagnostics.HasError() || retire.State.Raw.IsNull() || requests != 3 {
				t.Error("failed destroy forgotten or retried")
			}
		})
	}
}

func TestNotificationBundlingSettingsPlanChecksOmittedIntervalAgainstPrior(t *testing.T) {
	r := onpager.NewNotificationBundlingSettingsResource()
	s := configuredResource(t, r, func(http.ResponseWriter, *http.Request) { t.Error("planning must not perform an API request") })
	prior := valueState(t, s, bundlingValues(true))
	for _, tc := range []struct {
		window, repeat types.Int64
		invalid        bool
	}{
		{types.Int64Value(601), types.Int64Null(), true},
		{types.Int64Null(), types.Int64Value(44), true},
		{types.Int64Value(601), types.Int64Unknown(), false},
		{types.Int64Unknown(), types.Int64Value(44), false},
		{types.Int64Value(601), types.Int64Value(601), false},
	} {
		values := bundlingValues(true)
		values["bot_window_seconds"], values["bot_repeat_seconds"] = tc.window, tc.repeat
		raw := valueState(t, s, values).Raw
		req := resource.ModifyPlanRequest{
			State: prior, Config: tfsdk.Config{Schema: s, Raw: raw}, Plan: tfsdk.Plan{Schema: s, Raw: raw},
		}
		resp := resource.ModifyPlanResponse{Plan: req.Plan}
		if modifier, ok := r.(resource.ResourceWithModifyPlan); ok {
			modifier.ModifyPlan(t.Context(), req, &resp)
		}
		if resp.Diagnostics.HasError() != tc.invalid {
			t.Errorf("unexpected plan validation for window=%s repeat=%s: %v", tc.window, tc.repeat, resp.Diagnostics)
		}
	}
}

func TestNotificationBundlingSettingsUpdateSavesConcurrentChanges(t *testing.T) {
	for _, configured := range []bool{false, true} {
		r := onpager.NewNotificationBundlingSettingsResource()
		requests := 0
		s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
			requests++
			body, _ := io.ReadAll(q.Body)
			if q.Method != "PATCH" || string(body) != `{"enabled":true}` {
				t.Error("unchanged fields must not overwrite concurrent updates")
			}
			fmt.Fprint(w, strings.NewReplacer("false", "true", "1800", "1900").Replace(bundlingDisabled))
		})
		prior := valueState(t, s, bundlingValues(false))
		plan := bundlingValues(true)
		if !configured {
			plan["voice_repeat_seconds"] = types.Int64Unknown()
		}
		want := bundlingValues(true)
		want["voice_repeat_seconds"] = types.Int64Value(1900)
		resp := resource.UpdateResponse{State: prior}
		r.Update(t.Context(), resource.UpdateRequest{State: prior, Plan: tfsdk.Plan{Schema: s, Raw: valueState(t, s, plan).Raw}}, &resp)
		if requests != 1 || resp.Diagnostics.HasError() != configured || !resp.State.Raw.Equal(valueState(t, s, want).Raw) {
			t.Fatalf("concurrent change lost or retried, configured=%t: %v", configured, resp.Diagnostics)
		}
	}
}
