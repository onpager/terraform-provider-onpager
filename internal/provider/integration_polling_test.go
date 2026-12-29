package provider_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	onpager "github.com/onpager/terraform-provider-onpager/internal/provider"
)

func TestIntegrationPollingOriginAndCredentials(t *testing.T) {
	const base = "https://metrics.invalid"
	for _, tc := range []struct {
		name, url, kind string
		saved, secret   types.String
		version         types.Int64
		reject, send    bool
	}{
		{"path only", "https://METRICS.invalid:443/proxy", "bearer", types.StringValue("fixture"), types.StringValue("fixture"), types.Int64Value(1), false, false},
		{"omitted basic password", base + "/proxy", "basic", types.StringValue("fixture"), types.StringNull(), types.Int64Value(1), false, false},
		{"changed port", "https://metrics.invalid:8443", "bearer", types.StringValue("fixture"), types.StringValue("fixture"), types.Int64Value(1), true, false},
		{"changed scheme", "http://metrics.invalid", "basic", types.StringValue("fixture"), types.StringNull(), types.Int64Null(), true, false},
		{"changed host", "https://other.invalid", "bearer", types.StringValue("fixture"), types.StringValue("fixture"), types.Int64Null(), true, false},
		{"explicit resend", "https://other.invalid", "bearer", types.StringValue("fixture"), types.StringValue("fixture"), types.Int64Value(2), false, true},
		{"change credential", "https://other.invalid", "basic", types.StringValue("fixture"), types.StringValue("new"), types.Int64Value(1), false, true},
		{"empty password", "https://other.invalid", "basic", types.StringValue(""), types.StringValue(""), types.Int64Value(2), false, true},
		{"version only", base, "basic", types.StringValue("fixture"), types.StringValue("fixture"), types.Int64Value(2), false, true},
		{"version without secret", base, "basic", types.StringValue("fixture"), types.StringNull(), types.Int64Value(2), true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := onpager.NewIntegrationResource()
			writes := 0
			field := "token"
			if tc.kind == "basic" {
				field = "password"
			}
			s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
				if q.Method != "PATCH" {
					t.Error("unexpected request")
					return
				}
				writes++
				var in struct {
					Polling map[string]any `json:"polling"`
				}
				if json.NewDecoder(q.Body).Decode(&in) != nil {
					t.Error("invalid PATCH")
					return
				}
				val, present := in.Polling[field]
				if present != tc.send || present && val != tc.secret.ValueString() || in.Polling["credential_version"] != nil {
					t.Error("incorrect credential transmission")
				}
				w.WriteHeader(409)
			})
			value := func(url string, secret types.String, version types.Int64) tfsdk.State {
				v := integrationValues()
				poll := map[string]attr.Value{"enabled": types.BoolValue(false), "receivers": types.ListValueMust(types.StringType, nil), "respect_route_schedule": types.BoolValue(false), "interval_seconds": types.Int64Value(60), "base_url": types.StringValue(url), "auth_kind": types.StringValue(tc.kind), "username": types.StringValue(""), "password": types.StringNull(), "token": types.StringNull(), "has_secret": types.BoolValue(true), "credential_version": version}
				if tc.kind == "basic" {
					poll["username"] = types.StringValue("tester")
				}
				poll[field] = secret
				v["polling"] = types.ObjectValueMust(integrationPollTypes, poll)
				return valueState(t, s, v)
			}
			old := value(base, tc.saved, types.Int64Value(1))
			next := value(tc.url, tc.secret, tc.version)
			plan := tfsdk.Plan{Schema: s, Raw: next.Raw}
			config := tfsdk.Config{Schema: s, Raw: next.Raw}
			mod := resource.ModifyPlanResponse{Plan: plan}
			r.(resource.ResourceWithModifyPlan).ModifyPlan(t.Context(), resource.ModifyPlanRequest{Config: config, State: old, Plan: plan}, &mod)
			if mod.Diagnostics.HasError() != tc.reject {
				t.Errorf("unexpected plan validation: %v", mod.Diagnostics)
			}
			resp := resource.UpdateResponse{State: old}
			r.Update(t.Context(), resource.UpdateRequest{State: old, Plan: plan, Config: config}, &resp)
			if !resp.Diagnostics.HasError() || !resp.State.Raw.Equal(old.Raw) || tc.reject && writes != 0 || !tc.reject && writes != 1 {
				t.Errorf("wrong write count or state on failure, writes=%d", writes)
			}
		})
	}
}

func TestIntegrationPollingRejectsAppendedAPIPath(t *testing.T) {
	for _, kind := range []string{"prometheus", "alertmanager"} {
		suffix := "/api/v1/alerts"
		if kind == "alertmanager" {
			suffix = "/api/v2/alerts"
		}
		for _, url := range []string{"https://example.invalid" + suffix, "https://example.invalid/prefix" + suffix + "///", "https://example.invalid" + suffix + "/#", "https://example.invalid/prefix"} {
			r := onpager.NewIntegrationResource()
			s := configuredResource(t, r, func(http.ResponseWriter, *http.Request) { t.Error("validation must be local") })
			v := integrationValues()
			v["source_kind"] = types.StringValue(kind)
			v["polling"] = types.ObjectValueMust(integrationPollTypes, map[string]attr.Value{
				"enabled": types.BoolValue(false), "receivers": types.ListValueMust(types.StringType, nil), "respect_route_schedule": types.BoolValue(false), "interval_seconds": types.Int64Value(60), "base_url": types.StringValue(url), "auth_kind": types.StringValue("none"), "username": types.StringValue(""), "password": types.StringNull(), "token": types.StringNull(), "has_secret": types.BoolUnknown(), "credential_version": types.Int64Null(),
			})
			config := tfsdk.Config{Schema: s, Raw: valueState(t, s, v).Raw}
			var resp resource.ValidateConfigResponse
			r.(resource.ResourceWithValidateConfig).ValidateConfig(t.Context(), resource.ValidateConfigRequest{Config: config}, &resp)
			if resp.Diagnostics.HasError() != strings.Contains(url, suffix) {
				t.Errorf("wrong result for %s: %v", url, resp.Diagnostics)
			}
		}
	}
}

func TestIntegrationPollingCredentialDrift(t *testing.T) {
	const base = "https://first.invalid"
	const other = "https://second.invalid"
	r := onpager.NewIntegrationResource()
	writes := 0
	s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
		if q.Method != "GET" {
			writes++
			w.WriteHeader(409)
			return
		}
		w.Write([]byte(`{"id":"` + fTeam + `","name":"Metrics","source_kind":"alertmanager","revision":2,"enabled":true,"link_rules":[],"webhook_path":"/hooks/fixture","polling":{"enabled":false,"base_url":"https://second.invalid","interval_seconds":60,"auth_kind":"bearer","has_secret":true}}`))
	})
	value := func(kind, url string, version int64) tfsdk.State {
		v := integrationValues()
		v["source_kind"] = types.StringValue(kind)
		v["polling"] = types.ObjectValueMust(integrationPollTypes, map[string]attr.Value{
			"enabled": types.BoolValue(false), "receivers": types.ListValueMust(types.StringType, nil), "respect_route_schedule": types.BoolValue(false), "interval_seconds": types.Int64Value(60), "base_url": types.StringValue(url), "auth_kind": types.StringValue("bearer"), "username": types.StringValue(""), "password": types.StringNull(), "token": types.StringValue("synthetic-secret"), "has_secret": types.BoolValue(true), "credential_version": types.Int64Value(version),
		})
		return valueState(t, s, v)
	}
	old := value("alertmanager", base, 1)
	refreshed := resource.ReadResponse{State: old}
	temporalTestPrivate(&refreshed)
	for i := 0; i < 2; i++ {
		r.Read(t.Context(), resource.ReadRequest{State: refreshed.State, Private: refreshed.Private}, &refreshed)
		if refreshed.Diagnostics.HasError() {
			t.Fatal(refreshed.Diagnostics)
		}
	}
	for _, tc := range []struct {
		kind, url string
		version   int64
		reject    bool
	}{
		{"alertmanager", other, 1, true},
		{"alertmanager", "https://third.invalid", 1, true},
		{"alertmanager", base + "/proxy", 1, false},
		{"alertmanager", other, 2, false},
		{"prometheus", other, 1, true},
		{"prometheus", other, 2, false},
	} {
		prior := refreshed
		if tc.kind == "prometheus" {
			prior = resource.ReadResponse{State: old}
		}
		next := value(tc.kind, tc.url, tc.version)
		plan := tfsdk.Plan{Schema: s, Raw: next.Raw}
		config := tfsdk.Config{Schema: s, Raw: next.Raw}
		mod := resource.ModifyPlanResponse{Plan: plan, Private: prior.Private}
		r.(resource.ResourceWithModifyPlan).ModifyPlan(t.Context(), resource.ModifyPlanRequest{Config: config, State: prior.State, Plan: plan, Private: prior.Private}, &mod)
		if mod.Diagnostics.HasError() != tc.reject {
			t.Errorf("%+v unexpected plan diagnostics: %v", tc, mod.Diagnostics)
		}
		if tc.kind == "prometheus" {
			continue
		}
		writes = 0
		resp := resource.UpdateResponse{State: prior.State, Private: prior.Private}
		r.Update(t.Context(), resource.UpdateRequest{Config: config, State: prior.State, Plan: plan, Private: prior.Private}, &resp)
		if !resp.Diagnostics.HasError() || tc.reject && writes != 0 || !tc.reject && writes != 1 {
			t.Errorf("%+v unexpected number of writes %d", tc, writes)
		}
	}
}
