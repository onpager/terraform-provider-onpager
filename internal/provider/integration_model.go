package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

type integrationModel struct {
	PrometheusAutoResolve   types.Bool   `tfsdk:"prometheus_auto_resolve"`
	HeartbeatTimeoutSeconds types.Int64  `tfsdk:"heartbeat_timeout_seconds"`
	SentryClientSecret      types.String `tfsdk:"sentry_client_secret"`
	SentrySecretSet         types.Bool   `tfsdk:"sentry_secret_set"`
	SentryTagKeys           types.List   `tfsdk:"sentry_tag_keys"`
	ZabbixSeverityMap       types.List   `tfsdk:"zabbix_severity_map"`
	LinkRules               types.List   `tfsdk:"link_rules"`
	FormattedWebhookURL     types.String `tfsdk:"formatted_webhook_url"`
	ID                      types.String `tfsdk:"id"`
	Name                    types.String `tfsdk:"name"`
	SourceKind              types.String `tfsdk:"source_kind"`
	Enabled                 types.Bool   `tfsdk:"enabled"`
	Revision                types.Int64  `tfsdk:"revision"`
	WebhookPath             types.String `tfsdk:"webhook_path"`
	WebhookURL              types.String `tfsdk:"webhook_url"`
	Token                   types.String `tfsdk:"token"`
	Polling                 types.Object `tfsdk:"polling"`
}

type integrationPollingModel struct {
	CredentialVersion    types.Int64  `tfsdk:"credential_version"`
	Receivers            types.List   `tfsdk:"receivers"`
	RespectRouteSchedule types.Bool   `tfsdk:"respect_route_schedule"`
	Enabled              types.Bool   `tfsdk:"enabled"`
	BaseURL              types.String `tfsdk:"base_url"`
	IntervalSeconds      types.Int64  `tfsdk:"interval_seconds"`
	AuthKind             types.String `tfsdk:"auth_kind"`
	Username             types.String `tfsdk:"username"`
	Password             types.String `tfsdk:"password"`
	Token                types.String `tfsdk:"token"`
	HasSecret            types.Bool   `tfsdk:"has_secret"`
}

var integrationPollingTypes = map[string]attr.Type{
	"enabled": types.BoolType, "base_url": types.StringType, "interval_seconds": types.Int64Type,
	"auth_kind": types.StringType, "username": types.StringType, "password": types.StringType,
	"token": types.StringType, "has_secret": types.BoolType, "credential_version": types.Int64Type,
	"receivers": types.ListType{ElemType: types.StringType}, "respect_route_schedule": types.BoolType,
}

func integrationPollInput(ctx context.Context, obj types.Object) (*client.IntegrationPollingInput, diag.Diagnostics) {
	if obj.IsNull() {
		return nil, nil
	}
	var p integrationPollingModel
	d := obj.As(ctx, &p, basetypes.ObjectAsOptions{})
	if d.HasError() {
		return nil, d
	}
	receivers := []string{}
	d.Append(p.Receivers.ElementsAs(ctx, &receivers, false)...)
	return &client.IntegrationPollingInput{Receivers: &receivers, RespectRouteSchedule: p.RespectRouteSchedule.ValueBool(), Enabled: p.Enabled.ValueBool(), BaseURL: p.BaseURL.ValueString(), IntervalSeconds: p.IntervalSeconds.ValueInt64(), AuthKind: p.AuthKind.ValueString(), Username: p.Username.ValueString(), Password: stringPointer(p.Password), Token: stringPointer(p.Token)}, d
}

// A successful authenticated polling write requires a supplied or retained
// secret. Save it before a follow-up read can fail.
func committedPolling(plan types.Object) (types.Object, diag.Diagnostics) {
	if plan.IsNull() {
		return plan, nil
	}
	attrs := plan.Attributes()
	attrs["has_secret"] = types.BoolValue(!attrs["auth_kind"].Equal(types.StringValue("none")))
	return types.ObjectValue(integrationPollingTypes, attrs)
}

func integrationPollingEqual(a, b types.Object) bool {
	if a.IsNull() || b.IsNull() || a.IsUnknown() || b.IsUnknown() {
		return a.Equal(b)
	}
	aa, bb := a.Attributes(), b.Attributes()
	for _, key := range []string{"enabled", "base_url", "interval_seconds", "auth_kind", "username", "password", "token", "credential_version", "receivers", "respect_route_schedule"} {
		if !aa[key].Equal(bb[key]) {
			return false
		}
	}
	return true
}

func integrationState(ctx context.Context, v client.Integration, prior integrationModel) (integrationModel, diag.Diagnostics) {
	m := integrationModel{ID: types.StringValue(v.ID), Name: types.StringValue(v.Name), SourceKind: types.StringValue(v.SourceKind), Enabled: types.BoolValue(v.Enabled), Revision: types.Int64Value(v.Revision), WebhookPath: types.StringValue(v.WebhookPath), WebhookURL: types.StringNull(), Token: prior.Token, Polling: types.ObjectNull(integrationPollingTypes)}
	if v.WebhookURL != "" {
		m.WebhookURL = types.StringValue(v.WebhookURL)
	}
	if v.Token != "" {
		m.Token = types.StringValue(v.Token)
	}
	if m.Token.IsUnknown() {
		m.Token = types.StringNull()
	}
	var d diag.Diagnostics
	m.FormattedWebhookURL = prior.FormattedWebhookURL
	if m.FormattedWebhookURL.IsUnknown() {
		m.FormattedWebhookURL = types.StringNull()
	}
	if v.FormattedWebhookURL != "" {
		m.FormattedWebhookURL = types.StringValue(v.FormattedWebhookURL)
	}
	m.PrometheusAutoResolve = types.BoolPointerValue(v.PrometheusAutoResolve)
	m.HeartbeatTimeoutSeconds = types.Int64PointerValue(v.HeartbeatTimeoutSeconds)
	m.SentrySecretSet = types.BoolValue(v.SentrySecretSet)
	m.SentryClientSecret = types.StringNull()
	if v.SentrySecretSet {
		m.SentryClientSecret = prior.SentryClientSecret
	}
	m.SentryTagKeys, m.ZabbixSeverityMap = types.ListNull(types.StringType), types.ListNull(types.StringType)
	if v.SourceKind == "sentry" {
		m.SentryTagKeys = integrationStrings(v.SentryTagKeys)
	}
	if v.SourceKind == "zabbix" {
		m.ZabbixSeverityMap = integrationStrings(v.ZabbixSeverityMap)
	}
	rules := make([]integrationLinkModel, 0, len(v.LinkRules))
	// Do not inject nested defaults into server-provided rules. An omitted
	// optional field stays null unless a caller explicitly configured "".
	previous := prior.LinkRules.Elements()
	for i, r := range v.LinkRules {
		optional := func(key, value string) types.String {
			if value == "" {
				if i >= len(previous) || previous[i].IsNull() || previous[i].IsUnknown() {
					return types.StringNull()
				}
				old := previous[i].(types.Object).Attributes()[key]
				if old == nil || !old.Equal(types.StringValue("")) {
					return types.StringNull()
				}
			}
			return types.StringValue(value)
		}
		rules = append(rules, integrationLinkModel{Key: types.StringValue(r.Key), Title: types.StringValue(r.Title), TitleEN: optional("title_en", r.TitleEN), Fields: integrationStrings(r.Fields), Placement: types.StringValue(r.Placement), SuffixField: optional("suffix_field", r.SuffixField)})
	}
	m.LinkRules, d = types.ListValueFrom(ctx, integrationLinkType, rules)
	if v.Polling == nil {
		return m, d
	}
	// Omitting polling means disabled. The backend retains disabled settings;
	// retain a null declaration while no polling is enabled remotely.
	if prior.Polling.IsNull() && !v.Polling.Enabled {
		return m, d
	}
	old := integrationPollingModel{Password: types.StringNull(), Token: types.StringNull()}
	if !prior.Polling.IsNull() && !prior.Polling.IsUnknown() {
		d.Append(prior.Polling.As(ctx, &old, basetypes.ObjectAsOptions{})...)
	}
	p := v.Polling
	row := integrationPollingModel{Receivers: integrationStrings(p.Receivers), RespectRouteSchedule: types.BoolValue(p.RespectRouteSchedule), Enabled: types.BoolValue(p.Enabled), BaseURL: types.StringValue(p.BaseURL), IntervalSeconds: types.Int64Value(p.IntervalSeconds), AuthKind: types.StringValue(p.AuthKind), Username: types.StringValue(p.Username), Password: types.StringNull(), Token: types.StringNull(), HasSecret: types.BoolValue(p.HasSecret)}
	if !old.BaseURL.IsNull() && !old.BaseURL.IsUnknown() && canonicalPollingURL(old.BaseURL.ValueString()) == p.BaseURL {
		row.BaseURL = old.BaseURL
	}
	if p.HasSecret && old.AuthKind.ValueString() == p.AuthKind && samePollingOrigin(old.BaseURL.ValueString(), p.BaseURL) {
		row.CredentialVersion = old.CredentialVersion
		if p.AuthKind == "basic" {
			row.Password = old.Password
		} else if p.AuthKind == "bearer" {
			row.Token = old.Token
		}
	}
	obj, ds := types.ObjectValueFrom(ctx, integrationPollingTypes, row)
	d.Append(ds...)
	m.Polling = obj
	return m, d
}

type integrationLinkModel struct {
	Key         types.String `tfsdk:"key"`
	Title       types.String `tfsdk:"title"`
	TitleEN     types.String `tfsdk:"title_en"`
	Fields      types.List   `tfsdk:"fields"`
	Placement   types.String `tfsdk:"placement"`
	SuffixField types.String `tfsdk:"suffix_field"`
}

var integrationLinkType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"key": types.StringType, "title": types.StringType, "title_en": types.StringType,
	"fields": types.ListType{ElemType: types.StringType}, "placement": types.StringType, "suffix_field": types.StringType,
}}

func integrationStrings(ss []string) types.List {
	values := make([]attr.Value, len(ss))
	for i, s := range ss {
		values[i] = types.StringValue(s)
	}
	return types.ListValueMust(types.StringType, values)
}

// Optional server defaults stay outside a sparse PATCH until configured.
// Only send a credential when the user explicitly supplies a changed value.
func integrationOptions(ctx context.Context, plan, old integrationModel) (client.IntegrationOptions, diag.Diagnostics) {
	var d diag.Diagnostics
	var out client.IntegrationOptions
	changed := func(v, prior attr.Value) bool { return !v.IsUnknown() && !v.IsNull() && !v.Equal(prior) }
	if changed(plan.PrometheusAutoResolve, old.PrometheusAutoResolve) {
		out.PrometheusAutoResolve = plan.PrometheusAutoResolve.ValueBoolPointer()
	}
	if changed(plan.HeartbeatTimeoutSeconds, old.HeartbeatTimeoutSeconds) {
		out.HeartbeatTimeoutSeconds = plan.HeartbeatTimeoutSeconds.ValueInt64Pointer()
	}
	if changed(plan.SentryClientSecret, old.SentryClientSecret) {
		out.SentryClientSecret = plan.SentryClientSecret.ValueStringPointer()
	}
	stringsInput := func(v, prior types.List) *[]string {
		if !changed(v, prior) {
			return nil
		}
		values := []string{}
		d.Append(v.ElementsAs(ctx, &values, false)...)
		return &values
	}
	out.SentryTagKeys = stringsInput(plan.SentryTagKeys, old.SentryTagKeys)
	out.ZabbixSeverityMap = stringsInput(plan.ZabbixSeverityMap, old.ZabbixSeverityMap)
	if changed(plan.LinkRules, old.LinkRules) {
		var rows []integrationLinkModel
		d.Append(plan.LinkRules.ElementsAs(ctx, &rows, false)...)
		rules := make([]client.IntegrationLinkRule, 0, len(rows))
		for _, r := range rows {
			var fields []string
			d.Append(r.Fields.ElementsAs(ctx, &fields, false)...)
			rules = append(rules, client.IntegrationLinkRule{Key: r.Key.ValueString(), Title: r.Title.ValueString(), TitleEN: r.TitleEN.ValueString(), Fields: fields, Placement: r.Placement.ValueString(), SuffixField: r.SuffixField.ValueString()})
		}
		out.LinkRules = &rules
	}
	return out, d
}
