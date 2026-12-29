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

type teamAgentScenarioOverrideResource struct{ configuredResource }

type teamAgentScenarioOverrideModel struct {
	ProfileEnabled   types.Bool   `tfsdk:"profile_enabled"`
	ID               types.String `tfsdk:"id"`
	TeamID           types.String `tfsdk:"team_id"`
	ScenarioID       types.String `tfsdk:"scenario_id"`
	Prompt           types.String `tfsdk:"prompt"`
	Revision         types.Int64  `tfsdk:"revision"`
	OverrideRevision types.Int64  `tfsdk:"override_revision"`
}

func NewTeamAgentScenarioOverrideResource() resource.Resource {
	return &teamAgentScenarioOverrideResource{}
}

func (*teamAgentScenarioOverrideResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_team_agent_scenario_override"
}

func (*teamAgentScenarioOverrideResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	team := uuidAttribute("Team with a profile assigned to the scenario. Creating or editing the prompt requires an enabled profile. Changing this UUID replaces the override.")
	scenario := uuidAttribute("Shared enabled scenario that permits team customization. Changing this UUID replaces the override.")
	team.PlanModifiers = []planmodifier.String{stringplanmodifier.RequiresReplace()}
	scenario.PlanModifiers = []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manage one team's explicit prompt for a shared investigation scenario. Import an existing override before managing it. Destroy restores inheritance from the shared scenario.",
		Attributes: map[string]schema.Attribute{
			"profile_enabled":   schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the assigned profile is enabled. A disabled profile still allows reading, importing and resetting an existing instruction. Terraform never activates the profile through this resource."},
			"id":                schema.StringAttribute{Computed: true, MarkdownDescription: "Stable team_uuid/scenario_uuid identity, also used for import.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"team_id":           team,
			"scenario_id":       scenario,
			"prompt":            schema.StringAttribute{Required: true, Sensitive: true, MarkdownDescription: "Team instructions, 1–8192 UTF-8 bytes with at least one non-whitespace character. Terraform stores the exact text in sensitive state. Do not include credentials. Remove the resource to restore inheritance."},
			"revision":          schema.Int64Attribute{Computed: true, MarkdownDescription: "Shared scenario revision used together with override_revision to guard each team write."},
			"override_revision": schema.Int64Attribute{Computed: true, MarkdownDescription: "Revision of the team prompt. Update and reset use the saved revision. A stale shared or team revision returns HTTP 409."},
		},
	}
}

func (*teamAgentScenarioOverrideResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var v teamAgentScenarioOverrideModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &v)...)
	if !resp.Diagnostics.HasError() {
		validateScenarioPrompt(v.Prompt, &resp.Diagnostics)
	}
}

func (v teamAgentScenarioOverrideModel) identity() string {
	return v.TeamID.ValueString() + "/" + v.ScenarioID.ValueString()
}

func (v teamAgentScenarioOverrideModel) validIdentity() bool {
	return validID(v.TeamID.ValueString()) && validID(v.ScenarioID.ValueString()) && v.ID.ValueString() == v.identity()
}

func (v teamAgentScenarioOverrideModel) validateSaved(d *diag.Diagnostics) {
	if !v.validIdentity() || v.Revision.ValueInt64() <= 0 || v.OverrideRevision.ValueInt64() <= 0 {
		d.AddError("Missing team override identity or revisions", "Refresh the exact team and scenario to obtain both current revisions before changing the override.")
	}
}

func (r *teamAgentScenarioOverrideResource) save(ctx context.Context, v teamAgentScenarioOverrideModel, state *tfsdk.State, d *diag.Diagnostics) {
	if !v.validIdentity() || !client.ValidAgentPrompt(v.Prompt.ValueString()) {
		d.AddError("Invalid team scenario override", "Supply known team and scenario UUIDs and a nonblank prompt of at most 8192 UTF-8 bytes. Only destroy can reset the override.")
		return
	}
	receipt, err := r.client.PutTeamAgentScenario(ctx, v.TeamID.ValueString(), v.ScenarioID.ValueString(), v.Revision.ValueInt64(), v.OverrideRevision.ValueInt64(), v.Prompt.ValueString())
	if receipt.Committed {
		// Control accepts a nonempty prompt only for an enabled profile.
		v.ProfileEnabled = types.BoolValue(true)
		v.OverrideRevision = types.Int64Null()
		if receipt.Revision > 0 {
			v.OverrideRevision = types.Int64Value(receipt.Revision)
		}
		d.Append(state.Set(ctx, v)...)
	}
	if client.IsNotFound(err) {
		d.AddError("Team instruction cannot be written", "Control returned HTTP 404. Check the scenario assignment and whether its team profile is enabled. Disabled profiles permit only reading and resetting the instruction.")
		return
	}
	if err != nil {
		scenarioWriteDiagnostic(d, "save OnPager team investigation prompt", err)
	}
}

func (r *teamAgentScenarioOverrideResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var v teamAgentScenarioOverrideModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &v)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !client.ValidAgentPrompt(v.Prompt.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("prompt"), "Invalid team prompt", "Supply a known nonblank prompt of at most 8192 UTF-8 bytes.")
		return
	}
	current, err := r.client.GetTeamAgentScenario(ctx, v.TeamID.ValueString(), v.ScenarioID.ValueString())
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "read OnPager team scenario before creating an override", err)
		return
	}
	if !current.Inherited {
		resp.Diagnostics.AddError("Existing team scenario override requires import", "This team already has a prompt for the scenario. Import the override with team_uuid/scenario_uuid before applying.")
		return
	}
	if !current.Customizable {
		resp.Diagnostics.AddError("Team customization is disabled", "Enable customization on the shared scenario before creating a team prompt.")
		return
	}
	if !current.ProfileEnabled {
		resp.Diagnostics.AddError("Team profile is disabled", "Creating a team instruction requires an enabled profile. Existing instructions remain readable and can be reset.")
		return
	}
	v.ID = types.StringValue(v.identity())
	v.Revision, v.OverrideRevision = types.Int64Value(current.Revision), types.Int64Value(current.OverrideRevision)
	r.save(ctx, v, &resp.State, &resp.Diagnostics)
}

func (r *teamAgentScenarioOverrideResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var v teamAgentScenarioOverrideModel
	resp.Diagnostics.Append(req.State.Get(ctx, &v)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !v.validIdentity() {
		resp.Diagnostics.AddError("Invalid team scenario override identity", "Import the exact override with team_uuid/scenario_uuid.")
		return
	}
	current, err := r.client.GetTeamAgentScenario(ctx, v.TeamID.ValueString(), v.ScenarioID.ValueString())
	if err != nil {
		apiDiagnostic(&resp.Diagnostics, "read OnPager team investigation prompt", err)
		return
	}
	if current.Inherited {
		resp.State.RemoveResource(ctx)
		return
	}
	v.ProfileEnabled = types.BoolValue(current.ProfileEnabled)
	v.Prompt = types.StringValue(current.Prompt)
	v.Revision, v.OverrideRevision = types.Int64Value(current.Revision), types.Int64Value(current.OverrideRevision)
	resp.Diagnostics.Append(resp.State.Set(ctx, v)...)
}

func (r *teamAgentScenarioOverrideResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var v, old teamAgentScenarioOverrideModel
	resp.Diagnostics.Append(req.State.Get(ctx, &old)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &v)...)
	if resp.Diagnostics.HasError() {
		return
	}
	old.validateSaved(&resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if !v.TeamID.Equal(old.TeamID) || !v.ScenarioID.Equal(old.ScenarioID) {
		resp.Diagnostics.AddError("Immutable team scenario identity changed", "Changing team_id or scenario_id requires replacement.")
		return
	}
	old.Prompt = v.Prompt
	r.save(ctx, old, &resp.State, &resp.Diagnostics)
}

func (r *teamAgentScenarioOverrideResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var v teamAgentScenarioOverrideModel
	resp.Diagnostics.Append(req.State.Get(ctx, &v)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v.validateSaved(&resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	receipt, err := r.client.PutTeamAgentScenario(ctx, v.TeamID.ValueString(), v.ScenarioID.ValueString(), v.Revision.ValueInt64(), v.OverrideRevision.ValueInt64(), "")
	if err == nil {
		return
	}
	// Never rebase a reset. A later binding may reuse the same team revision.
	if (receipt.Uncertain || receipt.Committed) && ctx.Err() == nil {
		current, readErr := r.client.GetTeamAgentScenario(ctx, v.TeamID.ValueString(), v.ScenarioID.ValueString())
		if readErr != nil {
			apiDiagnostic(&resp.Diagnostics, "confirm the team instruction after an uncertain reset", readErr)
			return
		}
		if current.Inherited && current.Revision == v.Revision.ValueInt64() && current.OverrideRevision == v.OverrideRevision.ValueInt64()+1 {
			return
		}
		resp.Diagnostics.AddError("Team instruction reset could not be confirmed", "The current instruction or revisions differ from the expected reset. Refresh and review a new plan before retrying.")
		return
	}
	scenarioWriteDiagnostic(&resp.Diagnostics, "reset OnPager team investigation prompt", err)
}

func (*teamAgentScenarioOverrideResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	team, scenario, ok := splitImportID(req.ID)
	if !ok {
		resp.Diagnostics.AddError("Invalid team scenario override import ID", "Use team_uuid/scenario_uuid with two nonzero canonical lowercase UUIDs.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("team_id"), team)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("scenario_id"), scenario)...)
}
