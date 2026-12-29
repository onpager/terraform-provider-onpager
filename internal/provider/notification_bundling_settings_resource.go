package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

type notificationBundlingSettingsResource struct{ configuredResource }

type notificationBundlingModel struct {
	ID                 types.String `tfsdk:"id"`
	Enabled            types.Bool   `tfsdk:"enabled"`
	BotThreshold       types.Int64  `tfsdk:"bot_threshold"`
	BotWindowSeconds   types.Int64  `tfsdk:"bot_window_seconds"`
	VoiceWindowSeconds types.Int64  `tfsdk:"voice_window_seconds"`
	BotRepeatSeconds   types.Int64  `tfsdk:"bot_repeat_seconds"`
	VoiceRepeatSeconds types.Int64  `tfsdk:"voice_repeat_seconds"`
	MaxRows            types.Int64  `tfsdk:"max_rows"`
}

func NewNotificationBundlingSettingsResource() resource.Resource {
	return &notificationBundlingSettingsResource{}
}

func (*notificationBundlingSettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_notification_bundling_settings"
}

func (*notificationBundlingSettingsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	control := func(description string) schema.Int64Attribute {
		return schema.Int64Attribute{Optional: true, Computed: true, MarkdownDescription: description + " Omit or set to null to keep the current value."}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manage how OnPager combines automatic alert notifications into bot summaries and voice calls across the tenant.",
		Attributes: map[string]schema.Attribute{
			"id":                   schema.StringAttribute{Computed: true, MarkdownDescription: "Singleton ID and import key, always `tenant`.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"enabled":              schema.BoolAttribute{Required: true, MarkdownDescription: "Enable notification bundling. Disabling it preserves the saved intervals, bot threshold and row limit."},
			"bot_threshold":        control("Distinct problems needed for a bot summary, including the first alert or group. Range 3–100. Initially 6."),
			"bot_window_seconds":   control("Bot collection window in seconds, from 1 through 3600. Initially 30."),
			"voice_window_seconds": control("Voice collection window in seconds, from 1 through 3600. Initially 120."),
			"bot_repeat_seconds":   control("Minimum time in seconds between new bot summaries during a continuous burst, from `bot_window_seconds` through 86400. Initially 900."),
			"voice_repeat_seconds": control("Minimum time in seconds between calls during a continuous burst, from `voice_window_seconds` through 86400. Initially 900."),
			"max_rows":             control("Maximum number of items available to custom bot templates, from 1 through 10. Counts include every selected item. Initially 5."),
		},
	}
}

func notificationBundlingState(v client.NotificationBundlingSettings) notificationBundlingModel {
	return notificationBundlingModel{
		ID:                 types.StringValue("tenant"),
		Enabled:            types.BoolValue(v.Enabled),
		BotThreshold:       types.Int64Value(v.BotThreshold),
		BotWindowSeconds:   types.Int64Value(v.BotWindowSeconds),
		VoiceWindowSeconds: types.Int64Value(v.VoiceWindowSeconds),
		BotRepeatSeconds:   types.Int64Value(v.BotRepeatSeconds),
		VoiceRepeatSeconds: types.Int64Value(v.VoiceRepeatSeconds),
		MaxRows:            types.Int64Value(v.MaxRows),
	}
}

// Numeric controls are optional and computed. Omitted values can be unknown in
// the plan and must never turn into zeroes or reset a value saved in Control.
func (m notificationBundlingModel) changes(prior notificationBundlingModel) client.NotificationBundlingSettingsPatch {
	changed := func(next, old types.Int64) *int64 {
		if next.IsUnknown() || next.Equal(old) {
			return nil
		}
		return next.ValueInt64Pointer()
	}
	p := client.NotificationBundlingSettingsPatch{
		BotThreshold:       changed(m.BotThreshold, prior.BotThreshold),
		BotWindowSeconds:   changed(m.BotWindowSeconds, prior.BotWindowSeconds),
		VoiceWindowSeconds: changed(m.VoiceWindowSeconds, prior.VoiceWindowSeconds),
		BotRepeatSeconds:   changed(m.BotRepeatSeconds, prior.BotRepeatSeconds),
		VoiceRepeatSeconds: changed(m.VoiceRepeatSeconds, prior.VoiceRepeatSeconds),
		MaxRows:            changed(m.MaxRows, prior.MaxRows),
	}
	if !m.Enabled.IsUnknown() && !m.Enabled.Equal(prior.Enabled) {
		p.Enabled = m.Enabled.ValueBoolPointer()
	}
	return p
}

func (m notificationBundlingModel) validate(d *diag.Diagnostics) {
	if err := m.changes(notificationBundlingModel{}).Validate(); err != nil {
		d.AddError("Invalid notification bundling settings", err.Error())
	}
}

func (*notificationBundlingSettingsResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config notificationBundlingModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if !resp.Diagnostics.HasError() {
		config.validate(&resp.Diagnostics)
	}
}

// On updates, validate a single configured interval against the saved partner.
// Unknown expressions may resolve to a new pair, so only fill omitted values.
func (*notificationBundlingSettingsResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}
	var config, prior notificationBundlingModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if config.BotWindowSeconds.IsNull() {
		config.BotWindowSeconds = prior.BotWindowSeconds
	}
	if config.BotRepeatSeconds.IsNull() {
		config.BotRepeatSeconds = prior.BotRepeatSeconds
	}
	if config.VoiceWindowSeconds.IsNull() {
		config.VoiceWindowSeconds = prior.VoiceWindowSeconds
	}
	if config.VoiceRepeatSeconds.IsNull() {
		config.VoiceRepeatSeconds = prior.VoiceRepeatSeconds
	}
	config.validate(&resp.Diagnostics)
}

func (r *notificationBundlingSettingsResource) save(ctx context.Context, p tfsdk.Plan, prior *notificationBundlingModel, state *tfsdk.State, d *diag.Diagnostics) {
	var plan notificationBundlingModel
	d.Append(p.Get(ctx, &plan)...)
	if d.HasError() {
		return
	}
	if plan.Enabled.IsUnknown() || plan.Enabled.IsNull() {
		d.AddAttributeError(path.Root("enabled"), "Missing notification bundling setting", "Set enabled to true or false before applying.")
		return
	}

	var current client.NotificationBundlingSettings
	if prior == nil {
		var err error
		current, err = r.client.GetNotificationBundlingSettings(ctx)
		if err != nil {
			apiDiagnostic(d, "read existing OnPager notification bundling settings", err)
			return
		}
		if current.Enabled {
			d.AddError("Enabled notification bundling settings require import", "Import the literal ID tenant before applying, even when your configuration matches the current settings.")
			return
		}
	} else {
		current = prior.changes(notificationBundlingModel{}).Merge(client.NotificationBundlingSettings{})
	}

	patch := plan.changes(notificationBundlingState(current))
	if patch == (client.NotificationBundlingSettingsPatch{}) {
		d.Append(state.Set(ctx, notificationBundlingState(current))...)
		return
	}
	desired := notificationBundlingState(patch.Merge(current))
	desired.validate(d)
	if d.HasError() {
		return
	}
	saved, committed, err := r.client.PatchNotificationBundlingSettings(ctx, patch)
	if err != nil {
		if committed {
			d.Append(state.Set(ctx, desired)...)
		}
		apiDiagnostic(d, "update OnPager notification bundling settings", err)
		return
	}
	actual := notificationBundlingState(saved)
	d.Append(state.Set(ctx, actual)...)
	if plan.changes(actual) != (client.NotificationBundlingSettingsPatch{}) {
		d.AddError("Notification bundling settings changed during apply", "The saved settings differ from the plan. Review the current values and run a new plan.")
	}
}

func (r *notificationBundlingSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.save(ctx, req.Plan, nil, &resp.State, &resp.Diagnostics)
}

func (r *notificationBundlingSettingsResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	v, err := r.client.GetNotificationBundlingSettings(ctx)
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "read OnPager notification bundling settings", err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, notificationBundlingState(v))...)
}

func (r *notificationBundlingSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var prior notificationBundlingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if !resp.Diagnostics.HasError() {
		r.save(ctx, req.Plan, &prior, &resp.State, &resp.Diagnostics)
	}
}

func (r *notificationBundlingSettingsResource) Delete(ctx context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	disabled := false
	_, _, err := r.client.PatchNotificationBundlingSettings(ctx, client.NotificationBundlingSettingsPatch{Enabled: &disabled})
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "disable OnPager notification bundling", err)
	}
}

func (*notificationBundlingSettingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID != "tenant" {
		resp.Diagnostics.AddError("Invalid notification bundling settings import ID", "Use the literal singleton ID tenant.")
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
