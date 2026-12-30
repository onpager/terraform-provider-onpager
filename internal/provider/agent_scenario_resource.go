package provider

import (
	"context"
	"errors"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

type agentScenarioResource struct{ configuredResource }

type agentScenarioModel struct {
	ID           types.String `tfsdk:"id"`
	Name         types.String `tfsdk:"name"`
	Enabled      types.Bool   `tfsdk:"enabled"`
	Customizable types.Bool   `tfsdk:"customizable"`
	Profiles     types.Set    `tfsdk:"profiles"`
	Prompt       types.String `tfsdk:"prompt"`
	ChatMode     types.String `tfsdk:"chat_mode"`
	Revision     types.Int64  `tfsdk:"revision"`
}

func NewAgentScenarioResource() resource.Resource { return &agentScenarioResource{} }

func (*agentScenarioResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_agent_scenario"
}

func (*agentScenarioResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manage a shared investigation scenario, its profile bindings and ChatOps publication policy. All publications protect stored team prompts. Destroy disables the scenario and removes its bindings.",
		Attributes: map[string]schema.Attribute{
			"id":           idAttribute(),
			"name":         schema.StringAttribute{Required: true, MarkdownDescription: "Scenario name matching `[a-z][a-z0-9_-]{0,31}`. Unique in the tenant, including disabled scenarios. Renaming updates the existing UUID."},
			"enabled":      schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(true), MarkdownDescription: "Whether the scenario is available for investigations. Omission or null defaults to true. An enabled scenario requires at least one profile. Disabling retains the configured bindings."},
			"customizable": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false), MarkdownDescription: "Allow teams with assigned profiles to override the prompt. Omission or null defaults to false. Reset existing overrides before changing the shared definition."},
			"profiles":     schema.SetAttribute{Required: true, ElementType: types.StringType, MarkdownDescription: "Complete set of up to 100 enabled profile UUIDs, with at most one per team and one tenant profile. Use nonzero canonical lowercase UUIDs. Null is invalid. An empty set removes all bindings and requires enabled = false."},
			"prompt":       schema.StringAttribute{Required: true, Sensitive: true, MarkdownDescription: "Shared investigation instructions, 1–8192 UTF-8 bytes with at least one non-whitespace character. Terraform preserves whitespace and stores the text in sensitive state. Do not include credentials."},
			"chat_mode":    schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("off"), Validators: []validator.String{enumRule{"off", "link", "summary", "answer"}}, MarkdownDescription: "ChatOps publication mode. Omission or null defaults to `off`. Use `link` for a Control link, `summary` for status and link, or `answer` to share the full diagnosis with everyone in the original thread."},
			"revision":     schema.Int64Attribute{Computed: true, MarkdownDescription: "Shared publication revision. Update and destroy send the saved value in the request body. A stale revision returns HTTP 409."},
		},
	}
}

func validateScenarioPrompt(prompt types.String, d *diag.Diagnostics) {
	if !prompt.IsUnknown() && !client.ValidAgentPrompt(prompt.ValueString()) {
		d.AddAttributeError(path.Root("prompt"), "Invalid investigation prompt", "Provide a nonblank prompt of at most 8192 UTF-8 bytes.")
	}
}

func (*agentScenarioResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var v agentScenarioModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &v)...)
	if resp.Diagnostics.HasError() {
		return
	}
	validateScenarioPrompt(v.Prompt, &resp.Diagnostics)
	if !v.Name.IsUnknown() && !client.ValidAgentScenarioName(v.Name.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Invalid scenario name", "Use 1–32 lowercase ASCII letters, digits, underscores or hyphens, starting with a letter.")
	}
	if v.Profiles.IsUnknown() || v.Profiles.IsNull() {
		return
	}
	profiles := v.Profiles.Elements()
	if len(profiles) > 100 || len(profiles) == 0 && (v.Enabled.IsNull() || v.Enabled.ValueBool()) {
		resp.Diagnostics.AddAttributeError(path.Root("profiles"), "Invalid number of scenario profiles", "Select up to 100 profiles. An empty set requires enabled = false.")
	}
	for _, profile := range profiles {
		id, ok := profile.(types.String)
		if !ok || !id.IsUnknown() && !validID(id.ValueString()) {
			resp.Diagnostics.AddAttributeError(path.Root("profiles"), "Invalid scenario profile", "Each binding requires a nonzero canonical lowercase profile UUID.")
			return
		}
	}
}

func scenarioWriteDiagnostic(d *diag.Diagnostics, op string, err error) {
	var api *client.APIError
	if errors.As(err, &api) && api.StatusCode == 409 {
		if api.Code == "agent_scenario_overrides_present" {
			d.AddError("Team prompts block shared scenario publication", api.Error()+". Ask each affected team to restore inheritance before changing or disabling this scenario. Overrides on disabled profiles also block publication.")
		} else {
			d.AddError("Unable to "+op, api.Error()+". Check the saved revisions and unique scenario name, then refresh and review a new plan.")
		}
		return
	}
	apiDiagnostic(d, op, err)
}

func (v agentScenarioModel) input(ctx context.Context, d *diag.Diagnostics) client.AgentScenario {
	var profiles []string
	if v.Enabled.IsNull() || v.Enabled.IsUnknown() || v.Customizable.IsNull() || v.Customizable.IsUnknown() || v.Profiles.IsUnknown() || v.Profiles.IsNull() {
		d.AddError("Unknown scenario configuration", "The enabled and customizable flags and profile set must be known before publication.")
		return client.AgentScenario{}
	}
	d.Append(v.Profiles.ElementsAs(ctx, &profiles, false)...)
	return client.AgentScenario{Name: v.Name.ValueString(), Revision: v.Revision.ValueInt64(), Enabled: v.Enabled.ValueBool(), Customizable: v.Customizable.ValueBool(), Profiles: profiles, Prompt: v.Prompt.ValueString(), ChatMode: v.ChatMode.ValueString()}
}

func (r *agentScenarioResource) publish(ctx context.Context, v agentScenarioModel, state *tfsdk.State, d *diag.Diagnostics) {
	input := v.input(ctx, d)
	if d.HasError() {
		return
	}
	receipt, err := r.client.PutAgentScenario(ctx, v.ID.ValueString(), input)
	if receipt.Committed {
		v.Revision = types.Int64Null()
		if receipt.Revision > 0 {
			v.Revision = types.Int64Value(receipt.Revision)
		}
		d.Append(state.Set(ctx, v)...)
	}
	if err != nil && input.Revision == 0 && receipt.Uncertain {
		uncertainAgentCreate(d, v.ID.ValueString(), err)
	} else if err != nil {
		scenarioWriteDiagnostic(d, "publish OnPager investigation scenario "+v.ID.ValueString(), err)
	}
}

func (r *agentScenarioResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var v agentScenarioModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &v)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v.ID, v.Revision = types.StringValue(newRequestID()), types.Int64Value(0)
	r.publish(ctx, v, &resp.State, &resp.Diagnostics)
}

func (r *agentScenarioResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var v agentScenarioModel
	resp.Diagnostics.Append(req.State.Get(ctx, &v)...)
	if resp.Diagnostics.HasError() {
		return
	}
	current, found, err := r.client.GetAgentScenario(ctx, v.ID.ValueString())
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "read OnPager investigation scenario", err)
		return
	}
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}
	profiles, d := types.SetValueFrom(ctx, types.StringType, current.Profiles)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, agentScenarioModel{
		ID: v.ID, Name: types.StringValue(current.Name), Enabled: types.BoolValue(current.Enabled), Customizable: types.BoolValue(current.Customizable),
		Profiles: profiles, Prompt: types.StringValue(current.Prompt), ChatMode: types.StringValue(current.ChatMode), Revision: types.Int64Value(current.Revision),
	})...)
}

func (r *agentScenarioResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var v, old agentScenarioModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &v)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &old)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if old.Revision.ValueInt64() <= 0 {
		resp.Diagnostics.AddError("Missing shared scenario revision", "Refresh the scenario before updating it.")
		return
	}
	v.ID, v.Revision = old.ID, old.Revision
	r.publish(ctx, v, &resp.State, &resp.Diagnostics)
}

func (r *agentScenarioResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var v agentScenarioModel
	resp.Diagnostics.Append(req.State.Get(ctx, &v)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if v.Revision.ValueInt64() <= 0 {
		resp.Diagnostics.AddError("Missing shared scenario revision", "Refresh the scenario before disabling it.")
		return
	}
	v.Enabled, v.Profiles = types.BoolValue(false), types.SetValueMust(types.StringType, nil)
	input := v.input(ctx, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if _, err := r.client.PutAgentScenario(ctx, v.ID.ValueString(), input); err != nil {
		scenarioWriteDiagnostic(&resp.Diagnostics, "disable OnPager investigation scenario", err)
	}
}

func (*agentScenarioResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importEntity(ctx, req, resp)
}
