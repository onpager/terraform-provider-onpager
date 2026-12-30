package provider

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

type teamChannelResource struct{ configuredResource }

func NewTeamChannelResource() resource.Resource { return &teamChannelResource{} }

func (*teamChannelResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_team_channel"
}

func (*teamChannelResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	id := idAttribute()
	id.MarkdownDescription = "Team channel UUID. Use this ID in service bindings and schedule selections. Import with `team_uuid/channel_uuid`."
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manage a shared messenger destination in a team's channel catalog, including independent alert and on-call settings.",
		Attributes: map[string]schema.Attribute{
			"id":      id,
			"team_id": routingOwnerAttribute("team"),
			"alerts":  schema.BoolAttribute{Required: true, MarkdownDescription: "Send team alerts to this channel. Service bindings select their own channels independently."},
			"oncall":  schema.BoolAttribute{Required: true, MarkdownDescription: "Make this channel available for on-call schedule selections. Both flags may be false."},
			"label":   schema.StringAttribute{Optional: true, MarkdownDescription: "Configured label of 1–128 characters without control characters or surrounding whitespace. Required for `forum_topic`. Omit or set to null to clear it and use the derived display name."},
			"address": schema.SingleNestedAttribute{Required: true, Sensitive: true, MarkdownDescription: "Exact shared destination. Stored in Terraform state. Changing it updates the same UUID after OnPager verifies the new address. Remove dependent selections first.", Attributes: map[string]schema.Attribute{
				"bot_id": uuidAttribute("UUID of an enabled, visible bot used to verify this destination."),
				"scope": schema.SingleNestedAttribute{Required: true, MarkdownDescription: "The bot's addressing scope. Use the exact external identifiers reported by OnPager.", Attributes: map[string]schema.Attribute{
					"kind": schema.StringAttribute{Required: true, MarkdownDescription: "Use `bot_account` for Telegram or Pachca, `workspace` for Slack, `team` for Mattermost or `guild` for Discord."},
					"id":   schema.StringAttribute{Required: true, MarkdownDescription: "External scope ID, 1–512 UTF-8 bytes without control characters or surrounding whitespace."},
				}},
				"chat_id":  schema.StringAttribute{Required: true, MarkdownDescription: "External chat ID as a string, 1–255 ASCII letters, digits, underscores or hyphens. Telegram IDs are negative. Preserve all digits of Discord IDs."},
				"kind":     schema.StringAttribute{Required: true, MarkdownDescription: "Destination kind. Use `chat` for a shared chat. Telegram also accepts `broadcast`, `forum_general` and `forum_topic`."},
				"topic_id": schema.StringAttribute{Optional: true, MarkdownDescription: "Required only for `forum_topic`. Decimal string from 1 to 2147483647 without leading zeros. Omit for all other kinds."},
			}},
			"revision":     schema.Int64Attribute{Computed: true, MarkdownDescription: "Channel revision. Update and destroy require this channel's strong ETag."},
			"messenger":    schema.StringAttribute{Computed: true, MarkdownDescription: "Messenger reported by Control. May be empty when the bot is hidden."},
			"bot_name":     schema.StringAttribute{Computed: true, MarkdownDescription: "Current bot name. May be empty when the bot is hidden."},
			"availability": schema.StringAttribute{Computed: true, MarkdownDescription: "Observed availability, either `available` or `unavailable`. An unavailable channel remains in state."},
			"audience":     schema.StringAttribute{Computed: true, MarkdownDescription: "Audience reported by OnPager for this destination."},
			"display_name": schema.StringAttribute{Computed: true, Sensitive: true, MarkdownDescription: "Derived display name. May include destination details. Stored in Terraform state."},
		}}
}

type teamChannelModel struct {
	ID           types.String `tfsdk:"id"`
	TeamID       types.String `tfsdk:"team_id"`
	Revision     types.Int64  `tfsdk:"revision"`
	Alerts       types.Bool   `tfsdk:"alerts"`
	Oncall       types.Bool   `tfsdk:"oncall"`
	Label        types.String `tfsdk:"label"`
	Address      types.Object `tfsdk:"address"`
	Messenger    types.String `tfsdk:"messenger"`
	BotName      types.String `tfsdk:"bot_name"`
	DisplayName  types.String `tfsdk:"display_name"`
	Availability types.String `tfsdk:"availability"`
	Audience     types.String `tfsdk:"audience"`
}

func (m teamChannelModel) input() client.TeamChannelInput {
	a := m.Address.Attributes()
	scope, _ := a["scope"].(types.Object)
	s := scope.Attributes()
	topic, _ := a["topic_id"].(types.String)
	return client.TeamChannelInput{
		Alerts: m.Alerts.ValueBool(),
		Oncall: m.Oncall.ValueBool(),
		Label:  m.Label.ValueStringPointer(),
		Address: &client.TeamChannelAddress{
			BotID:   botString(a, "bot_id"),
			Scope:   client.TeamChannelScope{Kind: botString(s, "kind"), ID: botString(s, "id")},
			ChatID:  botString(a, "chat_id"),
			Kind:    botString(a, "kind"),
			TopicID: topic.ValueStringPointer(),
		},
	}
}

func (*teamChannelResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m teamChannelModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() || botUnknown(m.Address) || m.Label.IsUnknown() {
		return
	}
	if err := m.input().Validate(); err != nil {
		resp.Diagnostics.AddError("Invalid team channel", err.Error())
	}
}

func teamChannelState(ctx context.Context, v client.TeamChannel) teamChannelModel {
	a := v.Address
	scope := types.ObjectValueMust(
		map[string]attr.Type{"kind": types.StringType, "id": types.StringType},
		map[string]attr.Value{"kind": types.StringValue(a.Scope.Kind), "id": types.StringValue(a.Scope.ID)},
	)
	address := types.ObjectValueMust(map[string]attr.Type{
		"bot_id": types.StringType, "scope": scope.Type(ctx), "kind": types.StringType,
		"chat_id": types.StringType, "topic_id": types.StringType,
	}, map[string]attr.Value{
		"bot_id":   types.StringValue(a.BotID),
		"scope":    scope,
		"kind":     types.StringValue(a.Kind),
		"chat_id":  types.StringValue(a.ChatID),
		"topic_id": types.StringPointerValue(a.TopicID),
	})
	return teamChannelModel{
		ID:           types.StringValue(v.ID),
		TeamID:       types.StringValue(v.TeamID),
		Revision:     types.Int64Value(v.Revision),
		Alerts:       types.BoolValue(v.Alerts),
		Oncall:       types.BoolValue(v.Oncall),
		Label:        types.StringPointerValue(v.Label),
		Address:      address,
		Messenger:    types.StringValue(v.Messenger),
		BotName:      types.StringValue(v.BotName),
		DisplayName:  types.StringValue(v.DisplayName),
		Availability: types.StringValue(v.Availability),
		Audience:     types.StringValue(v.Audience),
	}
}

func (r *teamChannelResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var old teamChannelModel
	resp.Diagnostics.Append(req.State.Get(ctx, &old)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := r.client.GetTeamChannel(ctx, old.TeamID.ValueString(), old.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "read OnPager team channel", err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, teamChannelState(ctx, v))...)
}

func (r *teamChannelResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.save(ctx, req.Plan, nil, &resp.State, &resp.Diagnostics)
}

func (r *teamChannelResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var old teamChannelModel
	resp.Diagnostics.Append(req.State.Get(ctx, &old)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if old.Revision.ValueInt64() <= 0 {
		resp.Diagnostics.AddError("Missing channel revision", "Refresh the team channel before updating it.")
		return
	}
	r.save(ctx, req.Plan, &old, &resp.State, &resp.Diagnostics)
}

func (r *teamChannelResource) save(ctx context.Context, plan tfsdk.Plan, old *teamChannelModel, state *tfsdk.State, d *diag.Diagnostics) {
	var m teamChannelModel
	d.Append(plan.Get(ctx, &m)...)
	if d.HasError() {
		return
	}
	in := m.input()
	if err := in.Validate(); err != nil {
		d.AddError("Invalid team channel", err.Error())
		return
	}
	key := newRequestID()
	var v client.TeamChannel
	var err error
	if old == nil {
		v, err = r.client.CreateTeamChannel(ctx, m.TeamID.ValueString(), key, in)
	} else {
		if old.Address.Equal(m.Address) {
			in.Address = nil
		}
		v, err = r.client.UpdateTeamChannel(ctx, old.TeamID.ValueString(), old.ID.ValueString(), old.Revision.ValueInt64(), key, in)
	}
	if err == nil {
		observed := teamChannelState(ctx, v)
		if observed.Address.Equal(m.Address) {
			d.Append(state.Set(ctx, observed)...)
			return
		}
		err = errors.New("OnPager returned a different address after saving the team channel. Refresh before retrying")
	}
	if validID(v.ID) {
		// A committed write with an incomplete read must retain the declaration
		// and UUID, without authorizing another write using an unverified revision.
		partial := teamChannelModel{ID: types.StringValue(v.ID), TeamID: m.TeamID, Alerts: m.Alerts, Oncall: m.Oncall, Address: m.Address, Label: m.Label}
		d.Append(state.Set(ctx, partial)...)
	}
	var api *client.APIError
	var failed *client.TeamChannelVerificationError
	if validID(v.ID) || errors.As(err, &failed) || errors.As(err, &api) && api.StatusCode < 500 {
		apiDiagnostic(d, "save OnPager team channel", err)
		return
	}
	d.AddError("Unable to confirm OnPager team channel write", fmt.Sprintf("%s. Check the operation before applying again. Within 24 hours, recover the receipt with the same principal, method, path, body, original If-Match if present and Idempotency-Key %s. Import a confirmed channel outside state with team_uuid/channel_uuid.", err, key))
}

func (r *teamChannelResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var old teamChannelModel
	resp.Diagnostics.Append(req.State.Get(ctx, &old)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteTeamChannel(ctx, old.TeamID.ValueString(), old.ID.ValueString(), old.Revision.ValueInt64()); err != nil {
		apiDiagnostic(&resp.Diagnostics, "delete OnPager team channel", err)
	}
}

func (*teamChannelResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	routingScopedImport(ctx, req, resp, "team_id")
}
