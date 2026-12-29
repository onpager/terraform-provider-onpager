package provider

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"unicode"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

func (*integrationResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m integrationModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	kind := m.SourceKind.ValueString()
	if kind != "" {
		for _, check := range []struct {
			attr, source string
			present      bool
		}{
			{"heartbeat_timeout_seconds", "heartbeat", !m.HeartbeatTimeoutSeconds.IsNull()},
			{"prometheus_auto_resolve", "prometheus", !m.PrometheusAutoResolve.IsNull()},
			{"sentry_client_secret", "sentry", !m.SentryClientSecret.IsNull()},
			{"sentry_tag_keys", "sentry", !m.SentryTagKeys.IsNull()},
			{"zabbix_severity_map", "zabbix", !m.ZabbixSeverityMap.IsNull()},
		} {
			if check.present && kind != check.source {
				resp.Diagnostics.AddAttributeError(path.Root(check.attr), "Unsupported source setting", "This setting requires source_kind = "+check.source+".")
			}
		}
		if kind == "heartbeat" && m.HeartbeatTimeoutSeconds.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root("heartbeat_timeout_seconds"), "Missing heartbeat timeout", "Specify the maximum gap between pulses.")
		}
	}
	if v := m.SentryClientSecret; !v.IsNull() && !v.IsUnknown() {
		value := v.ValueString()
		if len(value) < 1 || len(value) > 4096 || strings.TrimSpace(value) != value || strings.ContainsAny(value, "\r\n\x00") {
			resp.Diagnostics.AddAttributeError(path.Root("sentry_client_secret"), "Invalid Sentry secret", "Use 1–4096 bytes without surrounding whitespace, CR, LF or NUL.")
		}
	}
	if v := m.ZabbixSeverityMap; !v.IsNull() && !v.IsUnknown() {
		if len(v.Elements()) != 6 {
			resp.Diagnostics.AddAttributeError(path.Root("zabbix_severity_map"), "Invalid severity count", "Specify exactly six severities for indices 0 through 5.")
		}
		for i, elem := range v.Elements() {
			if !elem.IsUnknown() && !slices.Contains([]string{"info", "low", "warning", "high", "critical", "disaster"}, elem.(types.String).ValueString()) {
				resp.Diagnostics.AddAttributeError(path.Root("zabbix_severity_map").AtListIndex(i), "Invalid Zabbix severity", "Use info, low, warning, high, critical or disaster.")
			}
		}
	}
	if len(m.LinkRules.Elements()) > 32 {
		resp.Diagnostics.AddAttributeError(path.Root("link_rules"), "Too many link rules", "Specify up to 32 rules.")
	}
	validateIntegrationNames(m.SentryTagKeys, path.Root("sentry_tag_keys"), 64, 256, true, resp)
	if resp.Diagnostics.HasError() || m.Polling.IsNull() || m.Polling.IsUnknown() {
		return
	}
	if kind != "" && kind != "prometheus" && kind != "alertmanager" {
		resp.Diagnostics.AddAttributeError(path.Root("polling"), "Unsupported polling source", "Only alertmanager and prometheus integrations support polling settings.")
	}
	var p integrationPollingModel
	resp.Diagnostics.Append(m.Polling.As(ctx, &p, basetypes.ObjectAsOptions{})...)
	if resp.Diagnostics.HasError() {
		return
	}
	base := path.Root("polling")
	validateIntegrationNames(p.Receivers, base.AtName("receivers"), 32, 255, false, resp)
	if kind == "prometheus" && (len(p.Receivers.Elements()) > 0 || p.RespectRouteSchedule.ValueBool()) {
		resp.Diagnostics.AddAttributeError(base, "Unsupported receiver filter", "Only Alertmanager supports receivers and route schedules.")
	}
	if p.RespectRouteSchedule.ValueBool() && !p.Receivers.IsUnknown() && len(p.Receivers.Elements()) == 0 {
		resp.Diagnostics.AddAttributeError(base.AtName("receivers"), "Missing Alertmanager receivers", "Select at least one receiver to respect route schedules.")
	}
	if !p.IntervalSeconds.IsNull() && !p.IntervalSeconds.IsUnknown() && (p.IntervalSeconds.ValueInt64() < 15 || p.IntervalSeconds.ValueInt64() > 3600) {
		resp.Diagnostics.AddAttributeError(base.AtName("interval_seconds"), "Invalid polling interval", "Use 15 through 3600 seconds.")
	}
	if !p.BaseURL.IsUnknown() {
		u, err := url.Parse(p.BaseURL.ValueString())
		valid := err == nil && u.Hostname() != "" && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil && u.RawQuery == "" && !u.ForceQuery && !strings.Contains(p.BaseURL.ValueString(), "#") && u.Opaque == "" && u.RawPath == "" && !strings.Contains(u.Path, "\\")
		if valid {
			for _, part := range strings.Split(u.Path, "/") {
				if part == "." || part == ".." {
					valid = false
				}
			}
		}
		if valid && pollingAPISuffix(kind, p.BaseURL.ValueString()) {
			resp.Diagnostics.AddAttributeError(base.AtName("base_url"), "Unexpected alerts API path", "Remove the source API suffix. Control appends the alerts path to the configured base URL.")
		} else if !valid {
			resp.Diagnostics.AddAttributeError(base.AtName("base_url"), "Invalid polling URL", "Use an HTTP(S) base URL without user information, query, fragment or dot path segments.")
		}
	}
	if p.AuthKind.IsUnknown() {
		return
	}
	kind = p.AuthKind.ValueString()
	if kind == "" {
		kind = "none"
	}
	switch kind {
	case "none":
		if !p.Password.IsNull() || !p.Token.IsNull() || p.Username.ValueString() != "" {
			resp.Diagnostics.AddAttributeError(base.AtName("auth_kind"), "Unexpected polling credentials", "Credentials require basic or bearer authentication.")
		}
	case "basic":
		if !p.Username.IsUnknown() && strings.TrimSpace(p.Username.ValueString()) == "" {
			resp.Diagnostics.AddAttributeError(base.AtName("username"), "Missing Basic username", "Basic authentication requires a username.")
		}
		if !p.Token.IsNull() {
			resp.Diagnostics.AddAttributeError(base.AtName("token"), "Inapplicable polling token", "Basic authentication uses password rather than token.")
		}
	case "bearer":
		if !p.Password.IsNull() || p.Username.ValueString() != "" {
			resp.Diagnostics.AddAttributeError(base.AtName("auth_kind"), "Inapplicable polling credentials", "Bearer authentication uses token only.")
		}
		if !p.Token.IsNull() && !p.Token.IsUnknown() && (p.Token.ValueString() == "" || strings.IndexFunc(p.Token.ValueString(), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0) {
			resp.Diagnostics.AddAttributeError(base.AtName("token"), "Invalid polling token", "A replacement Bearer token must be nonempty without whitespace or control characters.")
		}
	}
}

func validateIntegrationNames(list types.List, base path.Path, limit, maxBytes int, sentry bool, resp *resource.ValidateConfigResponse) {
	if len(list.Elements()) > limit {
		resp.Diagnostics.AddAttributeError(base, "Too many names", "Reduce the number of selected names to the documented limit.")
	}
	seen := map[string]bool{}
	for i, elem := range list.Elements() {
		if elem.IsUnknown() {
			continue
		}
		name := elem.(types.String).ValueString()
		if name == "" || strings.TrimSpace(name) != name || strings.IndexFunc(name, unicode.IsControl) >= 0 || seen[name] ||
			len(name) > maxBytes || sentry && (name == "alertname" || strings.HasPrefix(name, "sentry_")) {
			resp.Diagnostics.AddAttributeError(base.AtListIndex(i), "Invalid selection", "Use distinct, nonempty names without surrounding whitespace, control characters or reserved keys.")
		}
		seen[name] = true
	}
}
