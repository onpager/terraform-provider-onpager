package provider

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

type agentMCPServerResource struct{ configuredResource }

type agentMCPServerModel struct {
	ID           types.String `tfsdk:"id"`
	Name         types.String `tfsdk:"name"`
	URL          types.String `tfsdk:"url"`
	Enabled      types.Bool   `tfsdk:"enabled"`
	Token        types.String `tfsdk:"token"`
	TokenVersion types.Int64  `tfsdk:"token_version"`
	HasToken     types.Bool   `tfsdk:"has_token"`
	Tools        types.List   `tfsdk:"tools"`
	Revision     types.Int64  `tfsdk:"revision"`
}

var agentMCPToolType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"name": types.StringType, "description": types.StringType, "fixed_json": types.StringType,
}}

func NewAgentMCPServerResource() resource.Resource { return &agentMCPServerResource{} }
func (*agentMCPServerResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_agent_mcp_server"
}

func (*agentMCPServerResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manage one shared Model Context Protocol (MCP) server and its complete ordered list of approved read tools for OnPager investigations.",
		Attributes: map[string]schema.Attribute{
			"id":            idAttribute(),
			"name":          schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}, MarkdownDescription: "Immutable tenant-wide name used by profile grants. Must match `^[a-z][a-z0-9_]{0,15}$`. Changing the name replaces the server. Disabled names remain reserved."},
			"url":           schema.StringAttribute{Required: true, MarkdownDescription: "Absolute HTTPS endpoint, up to 16384 bytes, without credentials, query or fragment. HTTP and loopback addresses require deployment opt-ins. Changing the destination of a saved token requires explicit replacement or clearing."},
			"enabled":       schema.BoolAttribute{Required: true, MarkdownDescription: "Whether profiles can use this server. Set false to disable it while keeping its configuration and token. No default."},
			"token":         schema.StringAttribute{Optional: true, Sensitive: true, WriteOnly: true, MarkdownDescription: "Write-only bearer token, up to 4096 printable ASCII characters without spaces. Supply token_version with this argument. Omit or set null to retain the saved token at an unchanged URL. An empty string explicitly clears it when the version changes. Terraform never stores this value in state or plan."},
			"token_version": schema.Int64Attribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()}, MarkdownDescription: "Positive integer that triggers a token write on creation or change. Change it with token to replace or clear the credential. Omission retains the last recorded version. Null after import or creation without a token."},
			"has_token":     schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether Control has a saved bearer token. The API never returns its value."},
			"revision":      schema.Int64Attribute{Computed: true, MarkdownDescription: "Current server revision. Updates and destroy send the saved revision in the request body. A stale revision causes a conflict."},
			"tools": schema.ListNestedAttribute{Required: true, MarkdownDescription: "Complete ordered list of approved read tools. Use an empty list to approve none. Each profile separately grants access by server and tool name.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"name":        schema.StringAttribute{Required: true, MarkdownDescription: "Distinct tool name matching `^[a-zA-Z0-9_.-]{1,128}$`."},
					"description": schema.StringAttribute{Required: true, MarkdownDescription: "Operator-supplied description sent to the model. Must be nonblank and at most 1024 UTF-8 bytes."},
					"fixed_json":  schema.StringAttribute{Optional: true, MarkdownDescription: "JSON object of fixed tool arguments with unique keys. Numeric values retain their precision in nested objects and arrays. Supply JSON text directly for exact numeric literals. Omission, null and an empty object mean no fixed arguments. Stored in state. Do not include secrets."},
				}}},
		},
	}
}

// Control stores an omitted fixed argument map and an empty map identically.
func agentMCPFixedValue(prior types.String, observed json.RawMessage) types.String {
	if len(observed) == 0 || client.AgentJSONEqual(string(observed), "{}") {
		if client.AgentJSONEqual(prior.ValueString(), "{}") {
			return prior
		}
		return types.StringNull()
	}
	if client.AgentJSONEqual(prior.ValueString(), string(observed)) {
		return prior
	}
	return types.StringValue(string(observed))
}

func (m *agentMCPServerModel) observe(v client.AgentMCPServer) {
	retained := make(map[string]types.String)
	for _, elem := range m.Tools.Elements() {
		if elem.IsNull() || elem.IsUnknown() {
			continue
		}
		fields := elem.(types.Object).Attributes()
		retained[fields["name"].(types.String).ValueString()] = fields["fixed_json"].(types.String)
	}
	tools := make([]attr.Value, 0, len(v.Tools))
	for _, tool := range v.Tools {
		tools = append(tools, types.ObjectValueMust(agentMCPToolType.AttrTypes, map[string]attr.Value{
			"name": types.StringValue(tool.Name), "description": types.StringValue(tool.Description), "fixed_json": agentMCPFixedValue(retained[tool.Name], tool.Fixed),
		}))
	}
	m.Tools = types.ListValueMust(agentMCPToolType, tools)
	m.ID, m.Name = types.StringValue(v.ID), types.StringValue(v.Name)
	if url, err := client.NormalizeProviderBaseURL(m.URL.ValueString()); err != nil || url != v.URL {
		m.URL = types.StringValue(v.URL)
	}
	m.Enabled, m.HasToken = types.BoolValue(v.Enabled), types.BoolValue(v.HasToken)
	m.Revision, m.Token = types.Int64Value(v.Revision), types.StringNull()
}

func (m agentMCPServerModel) input() (client.AgentMCPServerWrite, error) {
	if m.Name.IsUnknown() || m.URL.IsUnknown() || m.Enabled.IsNull() || m.Enabled.IsUnknown() || m.Tools.IsNull() || m.Tools.IsUnknown() {
		return client.AgentMCPServerWrite{}, errors.New("supply known name, url, enabled and tools before applying")
	}
	in := client.AgentMCPServerWrite{Name: m.Name.ValueString(), URL: m.URL.ValueString(), Enabled: m.Enabled.ValueBool(), Tools: make([]client.AgentMCPTool, 0, len(m.Tools.Elements()))}
	for _, elem := range m.Tools.Elements() {
		if elem.IsNull() || elem.IsUnknown() {
			return in, errors.New("each MCP tool must be a known object")
		}
		fields := elem.(types.Object).Attributes()
		name, desc, fixed := fields["name"].(types.String), fields["description"].(types.String), fields["fixed_json"].(types.String)
		if name.IsUnknown() || desc.IsUnknown() || fixed.IsUnknown() {
			return in, errors.New("all MCP tool arguments must be known before applying")
		}
		tool := client.AgentMCPTool{Name: name.ValueString(), Description: desc.ValueString()}
		if !fixed.IsNull() {
			tool.Fixed = json.RawMessage(fixed.ValueString())
		}
		in.Tools = append(in.Tools, tool)
	}
	return in, nil
}

func (*agentMCPServerResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg agentMCPServerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() || cfg.Name.IsUnknown() || cfg.URL.IsUnknown() || cfg.Enabled.IsUnknown() {
		return
	}
	tools, err := cfg.Tools.ToTerraformValue(ctx)
	if err != nil || !tools.IsFullyKnown() {
		return
	}
	in, err := cfg.input()
	if err == nil {
		if !cfg.Token.IsUnknown() {
			in.Token = cfg.Token.ValueStringPointer()
		}
		err = in.Validate()
	}
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "configure OnPager MCP server", err)
	}
}

// A version change is the only signal that authorizes transmitting the
// write-only value. Never rebind a credential to a different destination.
func (cfg agentMCPServerModel) tokenAction(prior *agentMCPServerModel) (*string, error) {
	if cfg.Token.IsUnknown() || cfg.TokenVersion.IsUnknown() {
		return nil, errors.New("token and token_version must be known at apply")
	}
	if !cfg.Token.IsNull() && cfg.TokenVersion.IsNull() || !cfg.TokenVersion.IsNull() && cfg.TokenVersion.ValueInt64() <= 0 {
		return nil, errors.New("supply a positive token_version when setting or clearing the token")
	}
	if !cfg.TokenVersion.IsNull() && (prior == nil || !cfg.TokenVersion.Equal(prior.TokenVersion)) {
		if cfg.Token.IsNull() {
			return nil, errors.New("a new token_version requires a token, or an empty string to clear it")
		}
		return cfg.Token.ValueStringPointer(), nil
	}
	if prior != nil && prior.HasToken.ValueBool() {
		oldURL, _ := client.NormalizeProviderBaseURL(prior.URL.ValueString())
		newURL, _ := client.NormalizeProviderBaseURL(cfg.URL.ValueString())
		if oldURL != newURL {
			return nil, errors.New("changing a credentialed MCP URL requires a new token_version and an explicit token or empty string")
		}
	}
	return nil, nil
}

func (*agentMCPServerResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var cfg agentMCPServerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() || cfg.Token.IsUnknown() || cfg.TokenVersion.IsUnknown() || cfg.URL.IsUnknown() || cfg.Name.IsUnknown() {
		return
	}
	var prior *agentMCPServerModel
	if !req.State.Raw.IsNull() {
		var m agentMCPServerModel
		resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
		if resp.Diagnostics.HasError() {
			return
		}
		if cfg.Name.Equal(m.Name) {
			prior = &m
		}
	}
	if _, err := cfg.tokenAction(prior); err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("token_version"), "Invalid MCP token change", err.Error())
	}
}

func (r *agentMCPServerResource) save(ctx context.Context, prior *agentMCPServerModel, plan tfsdk.Plan, config tfsdk.Config, state *tfsdk.State, diags *diag.Diagnostics) {
	var m, cfg agentMCPServerModel
	diags.Append(plan.Get(ctx, &m)...)
	diags.Append(config.Get(ctx, &cfg)...)
	if diags.HasError() {
		return
	}
	in, err := m.input()
	if err != nil {
		apiDiagnostic(diags, "configure OnPager MCP server", err)
		return
	}
	cfg.URL = m.URL
	in.Token, err = cfg.tokenAction(prior)
	if err != nil {
		diags.AddAttributeError(path.Root("token_version"), "Invalid MCP token change", err.Error())
		return
	}
	m.Token, m.TokenVersion = types.StringNull(), cfg.TokenVersion
	m.HasToken = types.BoolValue(false)
	if prior == nil {
		m.ID = types.StringValue(newRequestID())
	} else {
		if !m.Name.Equal(prior.Name) || prior.Revision.ValueInt64() <= 0 || prior.HasToken.IsNull() || prior.HasToken.IsUnknown() {
			diags.AddError("Invalid MCP server update", "A name change requires replacement. Refresh the server to obtain its current revision and token status before updating.")
			return
		}
		m.ID, m.HasToken = prior.ID, prior.HasToken
		if m.TokenVersion.IsNull() {
			m.TokenVersion = prior.TokenVersion
		}
		in.Revision = prior.Revision.ValueInt64()
	}
	if in.Token != nil {
		m.HasToken = types.BoolValue(*in.Token != "")
	}
	receipt, err := r.client.PutAgentMCPServer(ctx, m.ID.ValueString(), in)
	if receipt.Committed {
		m.Revision = types.Int64Null()
		if receipt.Revision > 0 {
			m.Revision = types.Int64Value(receipt.Revision)
		}
		diags.Append(state.Set(ctx, m)...)
	}
	if err != nil && prior == nil && receipt.Uncertain {
		uncertainAgentCreate(diags, m.ID.ValueString(), err)
	} else if err != nil {
		apiDiagnostic(diags, "save OnPager MCP server", err)
	}
}

func (r *agentMCPServerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.save(ctx, nil, req.Plan, req.Config, &resp.State, &resp.Diagnostics)
}

func (r *agentMCPServerResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var prior agentMCPServerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if !resp.Diagnostics.HasError() {
		r.save(ctx, &prior, req.Plan, req.Config, &resp.State, &resp.Diagnostics)
	}
}

func (r *agentMCPServerResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m agentMCPServerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, found, err := r.client.GetAgentMCPServer(ctx, m.ID.ValueString())
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "read OnPager MCP server", err)
		return
	}
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}
	if !m.Name.IsNull() && m.Name.ValueString() != v.Name {
		resp.Diagnostics.AddError("Unexpected MCP server name", "The server's immutable name differs from the name recorded in state.")
		return
	}
	m.observe(v)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *agentMCPServerResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m agentMCPServerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if m.Revision.ValueInt64() <= 0 {
		resp.Diagnostics.AddError("Missing MCP server revision", "Refresh the server to obtain its current revision before disabling it.")
		return
	}
	in, err := m.input()
	if err == nil {
		in.Enabled, in.Token, in.Revision = false, new(""), m.Revision.ValueInt64()
		_, err = r.client.PutAgentMCPServer(ctx, m.ID.ValueString(), in)
	}
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "disable OnPager MCP server and clear its token", err)
	}
}

func (*agentMCPServerResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importEntity(ctx, req, resp)
}
