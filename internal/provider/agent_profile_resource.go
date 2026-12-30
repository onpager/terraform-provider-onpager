package provider

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

type agentProfileResource struct{ configuredResource }

type agentProfileModel struct {
	ID             types.String `tfsdk:"id"`
	TeamID         types.String `tfsdk:"team_id"`
	Revision       types.Int64  `tfsdk:"revision"`
	OpenCode       types.String `tfsdk:"opencode_json"`
	Grants         types.Map    `tfsdk:"grants"`
	MaxTokens      types.Int64  `tfsdk:"max_tokens"`
	MaxTools       types.Int64  `tfsdk:"max_tools"`
	TimeoutSeconds types.Int64  `tfsdk:"timeout_seconds"`
	Secrets        types.Map    `tfsdk:"secrets"`
	SecretsVersion types.Int64  `tfsdk:"secrets_version"`
}

var agentGrantType = types.SetType{ElemType: types.StringType}

const (
	profileDefaultTokens  = 32000
	profileDefaultTools   = 15
	profileDefaultTimeout = 120
)

func NewAgentProfileResource() resource.Resource { return &agentProfileResource{} }
func (*agentProfileResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_agent_profile"
}
func (*agentProfileResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{MarkdownDescription: "Manage an investigation agent profile for incidents or one team's alerts. The profile owns its OpenCode document, tool grants and execution limits.", Attributes: map[string]schema.Attribute{
		"id":              idAttribute(),
		"revision":        schema.Int64Attribute{Computed: true, MarkdownDescription: "Current profile revision. Changes and destroy use this revision to detect concurrent updates."},
		"team_id":         schema.StringAttribute{Optional: true, Validators: []validator.String{stringRule{uuid: true}}, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}, MarkdownDescription: "Immutable team UUID for alert investigations. Omit or set to null for incident investigations. Changing the scope replaces the profile."},
		"opencode_json":   schema.StringAttribute{Required: true, Sensitive: true, MarkdownDescription: "OpenCode configuration as a JSON object string from file() or jsonencode(). Include model, default_agent, agents and providers. Each provider can reference one credential by name in env. Use unique JSON keys and keep secret values out of the document. Terraform redacts this sensitive document in CLI output and stores it in state. Control limits the complete profile request to 1 MiB."},
		"grants":          schema.MapAttribute{Optional: true, Computed: true, ElementType: agentGrantType, Default: mapdefault.StaticValue(types.MapValueMust(agentGrantType, map[string]attr.Value{})), MarkdownDescription: "Complete map of shared MCP server names to nonempty sets of approved tool names. Each server name starts with a lowercase ASCII letter and contains up to 16 lowercase letters, digits or underscores. Tool names contain 1–128 ASCII letters, digits, underscores, dots or hyphens. Omission, null or an empty map grants no tools."},
		"max_tokens":      schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(profileDefaultTokens), MarkdownDescription: "Total token budget per investigation. Set at least 256 tokens or use -1 for no token limit. Omission, null and 0 use 32000."},
		"max_tools":       schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(profileDefaultTools), Validators: []validator.Int64{integerRange{-1, math.MaxInt64}}, MarkdownDescription: "Maximum number of tool calls per investigation. Set a positive count or use -1 for no call limit. Omission, null and 0 use 15."},
		"timeout_seconds": schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(profileDefaultTimeout), Validators: []validator.Int64{integerRange{0, 120}}, MarkdownDescription: "Investigation timeout in seconds, from 1 through 120. Omission, null and 0 use 120."},
		"secrets":         schema.MapAttribute{Optional: true, WriteOnly: true, Sensitive: true, ElementType: types.StringType, MarkdownDescription: "Write-only map of OpenCode env names to model credentials of 1–4096 visible ASCII characters each. Supply all referenced values on creation and replacement. On update, change secrets_version to send the supplied entries. Omitted entries retain eligible bindings. Terraform never stores this map in plans or state."},
		"secrets_version": schema.Int64Attribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()}, Validators: []validator.Int64{integerRange{1, math.MaxInt64}}, MarkdownDescription: "Positive rotation marker required when supplying secrets. Change it with the credentials to rotate or rebind. Keeping it unchanged prevents replay. Omit both arguments to retain the last marker and eligible saved credentials. Import leaves the marker null."},
	}}
}

func profileGrants(v types.Map, planning bool) (map[string][]string, error) {
	if v.IsUnknown() && !planning {
		return nil, errors.New("resolve all tool grants before applying the profile")
	}
	grants := make(map[string][]string)
	for server, value := range v.Elements() {
		if value.IsUnknown() && planning {
			continue
		}
		set := value.(types.Set)
		if set.IsNull() || set.IsUnknown() {
			return nil, errors.New("each MCP server requires a known nonempty set of tool names")
		}
		tools := make([]string, 0, len(set.Elements()))
		for _, tool := range set.Elements() {
			if tool.IsUnknown() && planning {
				return nil, nil
			}
			if tool.IsNull() || tool.IsUnknown() {
				return nil, errors.New("resolve all tool names before applying the profile")
			}
			tools = append(tools, tool.(types.String).ValueString())
		}
		slices.Sort(tools)
		grants[server] = tools
	}
	return grants, client.ValidateAgentProfileGrants(grants)
}

func (*agentProfileResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config agentProfileModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !config.OpenCode.IsUnknown() && !config.OpenCode.IsNull() {
		if _, err := client.AgentProfileReferences(config.OpenCode.ValueString()); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("opencode_json"), "Invalid OpenCode profile", err.Error())
		}
	}
	if _, err := profileGrants(config.Grants, true); err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("grants"), "Invalid agent tool grants", err.Error())
	}
	if n := config.MaxTokens.ValueInt64(); n != 0 && n != -1 && n < 256 {
		resp.Diagnostics.AddAttributeError(path.Root("max_tokens"), "Invalid token budget", "Use -1, 0 or a budget of at least 256 tokens.")
	}
}

// Only configuration can hold write-only values. A saved version authorizes
// no replay, even when the configuration still supplies the old credentials.
func profileCredentials(config, prior agentProfileModel, planning bool) (map[string]string, error) {
	version := config.SecretsVersion
	if version.IsUnknown() || config.OpenCode.IsUnknown() || config.Secrets.IsUnknown() {
		if planning {
			return nil, nil
		}
		return nil, errors.New("resolve the OpenCode document, secrets and secrets_version before apply")
	}
	if !version.IsNull() && version.ValueInt64() < 1 || !config.Secrets.IsNull() && version.IsNull() {
		return nil, errors.New("supply a positive secrets_version with the write-only secrets map")
	}
	rotate := !version.IsNull() && !version.Equal(prior.SecretsVersion)
	var secrets map[string]string
	if rotate {
		if len(config.Secrets.Elements()) == 0 {
			return nil, errors.New("supply a nonempty secrets map when changing secrets_version")
		}
		secrets = make(map[string]string)
		for key, value := range config.Secrets.Elements() {
			if value.IsUnknown() && planning {
				return nil, nil
			}
			if value.IsNull() || value.IsUnknown() || value.(types.String).ValueString() == "" {
				return nil, errors.New("supply a known, nonempty credential for each entry in secrets")
			}
			secrets[key] = value.(types.String).ValueString()
		}
	}
	refs, err := client.AgentProfileReferences(config.OpenCode.ValueString())
	if err != nil {
		return nil, err
	}
	var old map[string]string
	if !prior.OpenCode.IsNull() {
		old, err = client.AgentProfileReferences(prior.OpenCode.ValueString())
		if err != nil {
			return nil, err
		}
	}
	for name, destination := range refs {
		if old[name] != destination && secrets[name] == "" {
			return nil, errors.New("a new OpenCode credential name or destination requires its value in secrets and a new secrets_version")
		}
	}
	return secrets, nil
}

func (*agentProfileResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var config, prior agentProfileModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	}
	if resp.Diagnostics.HasError() || config.TeamID.IsUnknown() {
		return
	}
	if !config.TeamID.Equal(prior.TeamID) {
		prior = agentProfileModel{}
	}
	if _, err := profileCredentials(config, prior, true); err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("secrets"), "Invalid agent profile credentials", err.Error())
	}
}

func (r *agentProfileResource) save(ctx context.Context, config tfsdk.Config, plan tfsdk.Plan, prior agentProfileModel, state *tfsdk.State, d *diag.Diagnostics) {
	var cfg, m agentProfileModel
	d.Append(config.Get(ctx, &cfg)...)
	d.Append(plan.Get(ctx, &m)...)
	if d.HasError() {
		return
	}
	creating := prior.ID.IsNull()
	if !creating && !m.TeamID.Equal(prior.TeamID) {
		d.AddError("Cannot update agent profile", "Changing team_id requires replacement.")
		return
	}
	if m.TeamID.IsUnknown() || m.MaxTokens.IsUnknown() || m.MaxTools.IsUnknown() || m.TimeoutSeconds.IsUnknown() || m.OpenCode.IsUnknown() {
		d.AddError("Incomplete agent profile", "Resolve all profile settings before apply.")
		return
	}
	cfg.OpenCode = m.OpenCode
	secrets, err := profileCredentials(cfg, prior, false)
	if err != nil {
		d.AddAttributeError(path.Root("secrets"), "Invalid agent profile credentials", err.Error())
		return
	}
	grants, err := profileGrants(m.Grants, false)
	if err != nil {
		d.AddAttributeError(path.Root("grants"), "Invalid agent tool grants", err.Error())
		return
	}
	m.ID = prior.ID
	if creating {
		m.ID = types.StringValue(newRequestID())
	}
	m.Secrets = types.MapNull(types.StringType)
	m.SecretsVersion = cfg.SecretsVersion
	if m.SecretsVersion.IsNull() {
		m.SecretsVersion = prior.SecretsVersion
	}
	if !creating && len(secrets) == 0 && m.Grants.Equal(prior.Grants) && m.MaxTools.Equal(prior.MaxTools) && m.MaxTokens.Equal(prior.MaxTokens) && m.TimeoutSeconds.Equal(prior.TimeoutSeconds) && client.AgentJSONEqual(m.OpenCode.ValueString(), prior.OpenCode.ValueString()) {
		// Record a formatting-only change without publishing a revision.
		m.Revision = prior.Revision
		d.Append(state.Set(ctx, m)...)
		return
	}
	in := client.AgentProfileInput{
		AgentProfileSettings: client.AgentProfileSettings{
			ID: m.ID.ValueString(), TeamID: m.TeamID.ValueStringPointer(), Revision: prior.Revision.ValueInt64(), Grants: grants,
			MaxTokens: m.MaxTokens.ValueInt64(), MaxTools: m.MaxTools.ValueInt64(), TimeoutSeconds: m.TimeoutSeconds.ValueInt64(),
		},
		OpenCode: json.RawMessage(m.OpenCode.ValueString()), Secrets: secrets,
	}
	receipt, err := r.client.SaveAgentProfile(ctx, in)
	if receipt.Committed {
		m.Revision = types.Int64Null()
		if receipt.Revision > 0 {
			m.Revision = types.Int64Value(receipt.Revision)
		}
		d.Append(state.Set(ctx, m)...)
	}
	if err != nil && creating && receipt.Uncertain {
		uncertainAgentCreate(d, m.ID.ValueString(), err)
	} else if err != nil {
		apiDiagnostic(d, "validate or save OnPager agent profile", err)
	}
}

func (r *agentProfileResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.save(ctx, req.Config, req.Plan, agentProfileModel{}, &resp.State, &resp.Diagnostics)
}

func (r *agentProfileResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var prior agentProfileModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !validID(prior.ID.ValueString()) || prior.Revision.ValueInt64() < 1 {
		resp.Diagnostics.AddError("Incomplete agent profile state", "Refresh the profile to obtain its UUID and revision before applying changes.")
		return
	}
	r.save(ctx, req.Config, req.Plan, prior, &resp.State, &resp.Diagnostics)
}

func profileBudget(prior types.Int64, observed, defaultValue int64) types.Int64 {
	if prior.Equal(types.Int64Value(0)) && observed == defaultValue {
		return prior
	}
	return types.Int64Value(observed)
}

func (r *agentProfileResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state agentProfileModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	doc, err := r.client.GetAgentProfile(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "read OnPager agent profile", err)
		return
	}
	scope := types.StringPointerValue(doc.TeamID)
	if !state.OpenCode.IsNull() && !state.TeamID.Equal(scope) {
		resp.Diagnostics.AddError("Inconsistent agent profile scope", "Control returned a different immutable team for this profile UUID.")
		return
	}
	state.TeamID = scope
	state.Revision = types.Int64Value(doc.Revision)
	if !client.AgentJSONEqual(state.OpenCode.ValueString(), doc.Document) {
		state.OpenCode = types.StringValue(doc.Document)
	}
	state.MaxTokens = profileBudget(state.MaxTokens, doc.MaxTokens, profileDefaultTokens)
	state.MaxTools = profileBudget(state.MaxTools, doc.MaxTools, profileDefaultTools)
	state.TimeoutSeconds = profileBudget(state.TimeoutSeconds, doc.TimeoutSeconds, profileDefaultTimeout)
	state.Secrets = types.MapNull(types.StringType)
	grants := make(map[string]attr.Value)
	for server, names := range doc.Grants {
		set, d := types.SetValueFrom(ctx, types.StringType, names)
		resp.Diagnostics.Append(d...)
		grants[server] = set
	}
	if resp.Diagnostics.HasError() {
		return
	}
	state.Grants = types.MapValueMust(agentGrantType, grants)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *agentProfileResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state agentProfileModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DisableAgentProfile(ctx, state.ID.ValueString(), state.Revision.ValueInt64()); err != nil {
		apiDiagnostic(&resp.Diagnostics, "disable OnPager agent profile", err)
	}
}

func (*agentProfileResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importEntity(ctx, req, resp)
}
