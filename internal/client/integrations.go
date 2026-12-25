package client

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
)

type IntegrationLinkRule struct {
	Key         string   `json:"key"`
	Title       string   `json:"title"`
	TitleEN     string   `json:"title_en,omitempty"`
	Fields      []string `json:"fields"`
	Placement   string   `json:"placement"`
	SuffixField string   `json:"suffix_field,omitempty"`
}

// Pointer slices distinguish an explicit empty replacement from omission.
type IntegrationOptions struct {
	PrometheusAutoResolve   *bool                  `json:"prometheus_auto_resolve,omitempty"`
	HeartbeatTimeoutSeconds *int64                 `json:"heartbeat_timeout_seconds,omitempty"`
	SentryClientSecret      *string                `json:"sentry_client_secret,omitempty"`
	SentryTagKeys           *[]string              `json:"sentry_tag_keys,omitempty"`
	ZabbixSeverityMap       *[]string              `json:"zabbix_severity_map,omitempty"`
	LinkRules               *[]IntegrationLinkRule `json:"link_rules,omitempty"`
}

type IntegrationPolling struct {
	Receivers            []string `json:"receivers"`
	RespectRouteSchedule bool     `json:"respect_route_schedule"`
	Enabled              bool     `json:"enabled"`
	BaseURL              string   `json:"base_url"`
	IntervalSeconds      int64    `json:"interval_seconds"`
	AuthKind             string   `json:"auth_kind"`
	Username             string   `json:"username"`
	HasSecret            bool     `json:"has_secret"`
}

type IntegrationPollingInput struct {
	Receivers            *[]string `json:"receivers,omitempty"`
	RespectRouteSchedule bool      `json:"respect_route_schedule,omitempty"`
	Enabled              bool      `json:"enabled"`
	BaseURL              string    `json:"base_url,omitempty"`
	IntervalSeconds      int64     `json:"interval_seconds,omitempty"`
	AuthKind             string    `json:"auth_kind,omitempty"`
	Username             string    `json:"username,omitempty"`
	Password             *string   `json:"password,omitempty"`
	Token                *string   `json:"token,omitempty"`
}

type Integration struct {
	PrometheusAutoResolve   *bool                 `json:"prometheus_auto_resolve"`
	HeartbeatTimeoutSeconds *int64                `json:"heartbeat_timeout_seconds"`
	SentrySecretSet         bool                  `json:"sentry_secret_set"`
	SentryTagKeys           []string              `json:"sentry_tag_keys"`
	ZabbixSeverityMap       []string              `json:"zabbix_severity_map"`
	LinkRules               []IntegrationLinkRule `json:"link_rules"`
	FormattedWebhookURL     string                `json:"formatted_webhook_url"`
	ID                      string                `json:"id"`
	Name                    string                `json:"name"`
	SourceKind              string                `json:"source_kind"`
	Enabled                 bool                  `json:"enabled"`
	Revision                int64                 `json:"revision"`
	WebhookPath             string                `json:"webhook_path"`
	WebhookURL              string                `json:"webhook_url"`
	Token                   string                `json:"token,omitempty"`
	Polling                 *IntegrationPolling   `json:"polling"`
}

type IntegrationInput struct {
	IntegrationOptions
	Name       string                   `json:"name"`
	SourceKind string                   `json:"source_kind"`
	Polling    *IntegrationPollingInput `json:"polling,omitempty"`
}

type IntegrationPatch struct {
	IntegrationOptions
	Name    *string                  `json:"name,omitempty"`
	Enabled *bool                    `json:"enabled,omitempty"`
	Polling *IntegrationPollingInput `json:"polling,omitempty"`
}

type IntegrationReceipt struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
}

func integrationPath(id string) string { return "/v1/integrations/" + url.PathEscape(id) }

var IntegrationKinds = []string{
	"alertmanager", "grafana_unified", "grafana_legacy", "generic_onpager_v1",
	"prometheus", "uptime_kuma", "heartbeat", "pagerduty_v2", "sentry", "zabbix",
	"grafana_oncall", "yandex_monium", "cloud_ru_advanced",
}

func validateIntegration(v Integration, expected string) error {
	if !validResponseID(v.ID) || (expected != "" && v.ID != expected) || v.Name == "" || v.Revision < 1 || !slices.Contains(IntegrationKinds, v.SourceKind) || v.WebhookPath == "" || v.LinkRules == nil || len(v.LinkRules) > 32 {
		return errors.New("OnPager returned an incomplete integration or unexpected identity")
	}
	if (v.SourceKind == "prometheus") != (v.PrometheusAutoResolve != nil) ||
		(v.SourceKind == "heartbeat") != (v.HeartbeatTimeoutSeconds != nil) ||
		v.HeartbeatTimeoutSeconds != nil && (*v.HeartbeatTimeoutSeconds < 1 || *v.HeartbeatTimeoutSeconds > 31536000) ||
		v.SourceKind == "zabbix" && len(v.ZabbixSeverityMap) != 6 {
		return errors.New("OnPager returned incomplete integration source settings")
	}
	if p := v.Polling; p != nil && (p.IntervalSeconds < 15 || p.IntervalSeconds > 3600 || (p.AuthKind != "none" && p.AuthKind != "basic" && p.AuthKind != "bearer")) {
		return errors.New("OnPager returned invalid integration polling settings")
	}
	return nil
}

func (c *Client) CreateIntegration(ctx context.Context, input IntegrationInput) (Integration, error) {
	var v Integration
	err := c.json(ctx, http.MethodPost, "/v1/integrations", input, &v, 0)
	if err == nil {
		err = validateIntegration(v, "")
		if err == nil && v.SourceKind != input.SourceKind {
			err = errors.New("OnPager returned an unexpected integration source")
		}
		if err == nil && v.SourceKind == "grafana_oncall" && v.FormattedWebhookURL == "" {
			err = errors.New("OnPager omitted the one-time Grafana OnCall URL")
		}
		if err == nil && v.SourceKind != "sentry" && v.Token == "" {
			err = errors.New("OnPager omitted the new integration's one-time token")
		}
	}
	return v, err
}

func (c *Client) GetIntegration(ctx context.Context, id string) (Integration, error) {
	var v Integration
	err := c.json(ctx, http.MethodGet, integrationPath(id), nil, &v, 0)
	if err == nil {
		err = validateIntegration(v, id)
	}
	return v, err
}

func (c *Client) UpdateIntegration(ctx context.Context, id string, revision int64, patch IntegrationPatch) (IntegrationReceipt, error) {
	if revision < 1 {
		return IntegrationReceipt{}, errors.New("a current integration revision is required")
	}
	var v IntegrationReceipt
	err := c.json(ctx, http.MethodPatch, integrationPath(id), patch, &v, revision)
	if err == nil && (v.ID != id || v.Revision < revision) {
		err = errors.New("OnPager returned an invalid integration mutation receipt")
	}
	return v, err
}

func (c *Client) DeleteIntegration(ctx context.Context, id string, revision int64) error {
	if revision < 1 {
		return errors.New("a current integration revision is required")
	}
	return allowAbsent(c.json(ctx, http.MethodDelete, integrationPath(id), nil, nil, revision))
}
