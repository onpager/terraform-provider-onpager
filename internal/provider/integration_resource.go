package provider

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

type integrationResource struct{ configuredResource }

func NewIntegrationResource() resource.Resource { return &integrationResource{} }
func (*integrationResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_integration"
}

func (*integrationResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{MarkdownDescription: "Manage an OnPager source integration, including source settings, alert links and optional polling.", Attributes: map[string]schema.Attribute{
		"id":                        idAttribute(),
		"name":                      schema.StringAttribute{Required: true, MarkdownDescription: "Nonempty integration name without leading or trailing whitespace.", Validators: []validator.String{stringRule{}}},
		"source_kind":               schema.StringAttribute{Required: true, MarkdownDescription: "Source format. Use `" + strings.Join(client.IntegrationKinds, "`, `") + "`. Changing it replaces the integration.", Validators: []validator.String{enumRule(client.IntegrationKinds)}, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
		"prometheus_auto_resolve":   schema.BoolAttribute{Optional: true, Computed: true, MarkdownDescription: "Prometheus/vmalert only. Resolve at the last advertised deadline unless renewed. Omit for the server default (true on creation) or to keep the current setting."},
		"heartbeat_timeout_seconds": schema.Int64Attribute{Optional: true, MarkdownDescription: "Required for heartbeat only. Maximum gap after the first pulse in seconds, including grace. Use 1 through 31536000.", Validators: []validator.Int64{integerRange{1, 31536000}}},
		"sentry_client_secret":      schema.StringAttribute{Optional: true, Sensitive: true, MarkdownDescription: "Sentry only. Supply a client secret of 1–4096 bytes without surrounding whitespace, CR, LF or NUL. Omission preserves the server secret. Configured secrets persist in Terraform state and cannot be recovered on import."},
		"sentry_secret_set":         schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the server stores a Sentry client secret."},
		"sentry_tag_keys":           schema.ListAttribute{Optional: true, Computed: true, ElementType: types.StringType, MarkdownDescription: "Sentry only. Ordered list of up to 64 distinct SDK tag keys. Omission keeps the server selection. Use an empty list to clear it."},
		"zabbix_severity_map":       schema.ListAttribute{Optional: true, Computed: true, ElementType: types.StringType, MarkdownDescription: "Zabbix only. Six severities in event order (0 through 5). Omission preserves the server mapping, initially `info`, `low`, `warning`, `high`, `critical`, `disaster`."},
		"formatted_webhook_url":     schema.StringAttribute{Computed: true, Sensitive: true, MarkdownDescription: "One-time Grafana OnCall credential URL or relative path. Stored in state and unavailable after import.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		"link_rules": schema.ListNestedAttribute{Optional: true, Computed: true, MarkdownDescription: "Up to 32 ordered alert links. Omission uses source defaults on creation and preserves current rules on update. An empty list disables links.", NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
			"key":          schema.StringAttribute{Required: true, MarkdownDescription: "Unique link identifier of up to 64 ASCII letters, digits, underscores or hyphens, beginning with a letter or digit."},
			"title":        schema.StringAttribute{Required: true, MarkdownDescription: "Link title of 1–160 characters."},
			"title_en":     schema.StringAttribute{Optional: true, MarkdownDescription: "Optional English title of up to 160 characters. Defaults to empty."},
			"placement":    schema.StringAttribute{Required: true, Validators: []validator.String{enumRule{"card", "menu", "hidden"}}, MarkdownDescription: "Link placement. Use `card`, `menu` or `hidden`."},
			"fields":       schema.ListAttribute{Required: true, ElementType: types.StringType, MarkdownDescription: "One through eight source fields in resolution order."},
			"suffix_field": schema.StringAttribute{Optional: true, MarkdownDescription: "Field supplying an optional link suffix. Defaults to empty."},
		}}},
		"enabled":      schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(true), MarkdownDescription: "Whether the integration accepts events and permits configured polling. Defaults to `true`. Disabled integrations remain in state."},
		"revision":     schema.Int64Attribute{Computed: true, MarkdownDescription: "Integration settings revision used in strong numeric `If-Match` for updates and deletion. Stale revisions report a conflict; run a new plan before retrying."},
		"webhook_path": schema.StringAttribute{Computed: true, MarkdownDescription: "Ingress webhook path supplied by the server for this integration."},
		"webhook_url":  schema.StringAttribute{Computed: true, MarkdownDescription: "Ingress webhook URL supplied when the server configures its public base URL; otherwise `null`. Never derived from the Control endpoint."},
		"token":        schema.StringAttribute{Computed: true, Sensitive: true, MarkdownDescription: "One-time webhook credential returned on creation except for Sentry, which uses a client secret. Preserved across refresh and updates; unavailable after import. Stored in Terraform state even though normal display is hidden by the sensitive marking. Token rotation is not implemented.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		"polling": schema.SingleNestedAttribute{Optional: true, MarkdownDescription: "Polling settings, accepted only for `alertmanager` and `prometheus`. Omission or `null` disables polling while the server retains disabled settings. Enabling polling lets the backend contact `base_url`; the provider sends no immediate poll command. Secrets are stored in Terraform state and cannot be recovered on import.", Attributes: map[string]schema.Attribute{
			"enabled":                schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false), MarkdownDescription: "Whether the backend polls the configured endpoint. Defaults to `false`. Polling also requires the integration to be enabled."},
			"base_url":               schema.StringAttribute{Required: true, MarkdownDescription: "Explicit nonempty HTTP(S) base URL, required even when polling is disabled. Must have a host and no user information, query, fragment, encoded path, backslashes, or dot path segments. Trailing slashes are accepted. Omit the alerts API suffix (`/api/v2/alerts` for Alertmanager or `/api/v1/alerts` for Prometheus and vmalert)."},
			"interval_seconds":       schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(60), MarkdownDescription: "Polling interval in whole seconds, from 15 through 3600. Defaults to 60; zero is invalid."},
			"auth_kind":              schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("none"), MarkdownDescription: "Authentication kind: `none` (default), `basic`, or `bearer`. `none` forbids credentials; `basic` uses username/password; `bearer` uses only token.", Validators: []validator.String{enumRule{"none", "basic", "bearer"}}},
			"username":               schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(""), MarkdownDescription: "Basic authentication username. Defaults to an empty string; a nonblank username is required for `basic`. Must be empty for `none` or `bearer`."},
			"password":               schema.StringAttribute{Optional: true, Sensitive: true, MarkdownDescription: "Basic authentication password, only for `basic`. Omission or `null` preserves a saved server secret only for the same authentication kind and origin; an empty string explicitly replaces it with an empty password. Configured values persist in Terraform state even though marked sensitive; the API never returns the secret."},
			"token":                  schema.StringAttribute{Optional: true, Sensitive: true, MarkdownDescription: "Bearer polling credential, only for `bearer`. Omission or `null` preserves a saved server secret only for the same authentication kind and origin. A replacement must be nonempty and contain no whitespace or control characters. Configured values persist in Terraform state even though marked sensitive; the API never returns the secret."},
			"receivers":              schema.ListAttribute{Optional: true, Computed: true, ElementType: types.StringType, Default: listdefault.StaticValue(integrationStrings(nil)), MarkdownDescription: "Up to 32 unique Alertmanager receiver names of 1–255 bytes. Defaults to an empty list, which clears the filter."},
			"respect_route_schedule": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false), MarkdownDescription: "Respect Alertmanager route schedules for the selected receivers. Requires at least one receiver. Defaults to false."},
			"credential_version":     schema.Int64Attribute{Optional: true, MarkdownDescription: "Positive local marker for an explicit credential write. Set or change it with a password or token to resend the same value, including after a scheme, host or effective port change. A different credential value normally needs no marker change. After external origin drift, use a new version to send any credential to a different origin. Omission or null does not force a write. Import cannot recover the marker."},
			"has_secret":             schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the backend stores a polling credential. This flag does not reveal or recover the secret."},
		}},
	}}
}

// A nonempty server-provided list of nested link rules makes Terraform
// propose an unknown list and invalidate all computed fields even when the
// configuration is unchanged. Keep the refreshed state only for a true no-op.
// Explicit empty lists are replacements, and unknown input is never ignored.
func (*integrationResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var config, plan, old integrationModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(req.State.Get(ctx, &old)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	creating := req.State.Raw.IsNull() || !plan.SourceKind.IsUnknown() && !plan.SourceKind.Equal(old.SourceKind)
	if pollingWriteSecret(old.Polling, plan.Polling, plan.SourceKind.ValueString(), true, creating, &resp.Diagnostics) {
		checkPollingOrigin(ctx, req.Private, plan.Polling, &resp.Diagnostics)
	}
	if resp.Diagnostics.HasError() || req.State.Raw.IsNull() || !config.LinkRules.IsNull() {
		return
	}
	if !plan.SourceKind.Equal(old.SourceKind) || !plan.Name.Equal(old.Name) || !plan.Enabled.Equal(old.Enabled) ||
		!plan.HeartbeatTimeoutSeconds.Equal(old.HeartbeatTimeoutSeconds) || !plan.SentryClientSecret.Equal(old.SentryClientSecret) ||
		!integrationPollingEqual(plan.Polling, old.Polling) {
		return
	}
	if !config.SentryTagKeys.IsNull() && !config.SentryTagKeys.Equal(old.SentryTagKeys) ||
		!config.ZabbixSeverityMap.IsNull() && !config.ZabbixSeverityMap.Equal(old.ZabbixSeverityMap) ||
		!config.PrometheusAutoResolve.IsNull() && !config.PrometheusAutoResolve.Equal(old.PrometheusAutoResolve) {
		return
	}
	resp.Plan.Raw = req.State.Raw
}

func (r *integrationResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan integrationModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	pollingWriteSecret(types.ObjectNull(integrationPollingTypes), plan.Polling, plan.SourceKind.ValueString(), false, true, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	poll, d := integrationPollInput(ctx, plan.Polling)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	opts, d := integrationOptions(ctx, plan, integrationModel{})
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	input := client.IntegrationInput{IntegrationOptions: opts, Name: plan.Name.ValueString(), SourceKind: plan.SourceKind.ValueString(), Polling: poll}
	// Create has no enabled field. For a disabled integration, configure polling
	// with the subsequent atomic disabled PATCH so it cannot start before disable.
	if !plan.Enabled.ValueBool() {
		input.Polling = nil
	}
	v, err := r.client.CreateIntegration(ctx, input)
	if err != nil {
		// A successful HTTP create can still carry an incomplete receipt. Keep
		// its trustworthy UUID/token so Terraform can refresh/retire the object.
		if validID(v.ID) {
			partial, ds := integrationState(ctx, v, plan)
			resp.Diagnostics.Append(ds...)
			partial.Name, partial.SourceKind, partial.SentryClientSecret = plan.Name, plan.SourceKind, plan.SentryClientSecret
			partial.ID, partial.Enabled = types.StringValue(v.ID), types.BoolValue(true)
			partial.Revision = types.Int64Null()
			if v.Revision > 0 {
				partial.Revision = types.Int64Value(v.Revision)
			}
			partial.WebhookPath, partial.WebhookURL, partial.Token = types.StringNull(), types.StringNull(), types.StringNull()
			if v.WebhookPath != "" {
				partial.WebhookPath = types.StringValue(v.WebhookPath)
			}
			if v.WebhookURL != "" {
				partial.WebhookURL = types.StringValue(v.WebhookURL)
			}
			if v.Token != "" {
				partial.Token = types.StringValue(v.Token)
			}
			partial.Polling = types.ObjectNull(integrationPollingTypes)
			resp.Diagnostics.Append(resp.State.Set(ctx, partial)...)
		}
		apiDiagnostic(&resp.Diagnostics, "create OnPager integration", err)
		return
	}
	m, d := integrationState(ctx, v, plan)
	resp.Diagnostics.Append(d...)
	if plan.Enabled.ValueBool() {
		rememberPollingDrift(ctx, resp.Private, plan.Polling, m.Polling, &resp.Diagnostics)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !plan.Enabled.ValueBool() {
		off := false
		receipt, err := r.client.UpdateIntegration(ctx, v.ID, v.Revision, client.IntegrationPatch{Enabled: &off, Polling: poll})
		if err != nil {
			apiDiagnostic(&resp.Diagnostics, "configure disabled OnPager integration", err)
			return
		}
		m.Enabled, m.Revision = types.BoolValue(false), types.Int64Value(receipt.Revision)
		m.Polling, d = committedPolling(plan.Polling)
		resp.Diagnostics.Append(d...)
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
		if resp.Diagnostics.HasError() {
			return
		}
		fresh, err := r.client.GetIntegration(ctx, v.ID)
		if err != nil {
			apiDiagnostic(&resp.Diagnostics, "refresh created OnPager integration", err)
			return
		}
		plan.Token, plan.FormattedWebhookURL = m.Token, m.FormattedWebhookURL
		m, d = integrationState(ctx, fresh, plan)
		resp.Diagnostics.Append(d...)
		rememberPollingDrift(ctx, resp.Private, plan.Polling, m.Polling, &resp.Diagnostics)
		resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
	}
}

func (r *integrationResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state integrationModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := r.client.GetIntegration(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "read OnPager integration", err)
		return
	}
	m, d := integrationState(ctx, v, state)
	resp.Diagnostics.Append(d...)
	rememberPollingDrift(ctx, resp.Private, state.Polling, m.Polling, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *integrationResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var state, plan integrationModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	opts, ds := integrationOptions(ctx, plan, state)
	resp.Diagnostics.Append(ds...)
	patch := client.IntegrationPatch{IntegrationOptions: opts}
	if !state.Name.Equal(plan.Name) {
		name := plan.Name.ValueString()
		patch.Name = &name
	}
	if !state.Enabled.Equal(plan.Enabled) {
		enabled := plan.Enabled.ValueBool()
		patch.Enabled = &enabled
	}
	if !integrationPollingEqual(state.Polling, plan.Polling) {
		var d diag.Diagnostics
		patch.Polling, d = integrationPollInput(ctx, plan.Polling)
		resp.Diagnostics.Append(d...)
		send := pollingWriteSecret(state.Polling, plan.Polling, plan.SourceKind.ValueString(), false, false, &resp.Diagnostics)
		if send {
			checkPollingOrigin(ctx, req.Private, plan.Polling, &resp.Diagnostics)
		}
		if patch.Polling != nil && !send {
			patch.Polling.Password, patch.Polling.Token = nil, nil
		}
		if plan.Polling.IsNull() {
			patch.Polling = &client.IntegrationPollingInput{Enabled: false}
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}
	if patch != (client.IntegrationPatch{}) {
		receipt, err := r.client.UpdateIntegration(ctx, state.ID.ValueString(), state.Revision.ValueInt64(), patch)
		if err != nil {
			apiDiagnostic(&resp.Diagnostics, "update OnPager integration", err)
			return
		}
		state.Name, state.Enabled, state.Revision = plan.Name, plan.Enabled, types.Int64Value(receipt.Revision)
		// Save actual successful settings with known computed values even if GET
		// later fails; the one-time token always comes from existing state.
		if opts.PrometheusAutoResolve != nil {
			state.PrometheusAutoResolve = plan.PrometheusAutoResolve
		}
		if opts.HeartbeatTimeoutSeconds != nil {
			state.HeartbeatTimeoutSeconds = plan.HeartbeatTimeoutSeconds
		}
		if opts.SentryClientSecret != nil {
			state.SentrySecretSet = types.BoolValue(true)
		}
		state.SentryClientSecret = plan.SentryClientSecret
		if opts.SentryTagKeys != nil {
			state.SentryTagKeys = plan.SentryTagKeys
		}
		if opts.ZabbixSeverityMap != nil {
			state.ZabbixSeverityMap = plan.ZabbixSeverityMap
		}
		if opts.LinkRules != nil {
			state.LinkRules = plan.LinkRules
		}
		if patch.Polling != nil {
			if resp.Private != nil {
				resp.Diagnostics.Append(resp.Private.SetKey(ctx, pollingDriftKey, nil)...)
			}
			state.Polling, ds = committedPolling(plan.Polling)
			resp.Diagnostics.Append(ds...)
		}
		resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	v, err := r.client.GetIntegration(ctx, state.ID.ValueString())
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "refresh updated OnPager integration", err)
		return
	}
	prior := plan
	prior.Token, prior.FormattedWebhookURL = state.Token, state.FormattedWebhookURL
	m, d := integrationState(ctx, v, prior)
	resp.Diagnostics.Append(d...)
	rememberPollingDrift(ctx, resp.Private, prior.Polling, m.Polling, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *integrationResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state integrationModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteIntegration(ctx, state.ID.ValueString(), state.Revision.ValueInt64()); err != nil {
		apiDiagnostic(&resp.Diagnostics, "delete OnPager integration", err)
	}
}
func (*integrationResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importEntity(ctx, req, resp)
}
