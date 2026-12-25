package provider

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

type productionCalendarYearResource struct{ configuredResource }
type productionYearModel struct {
	ID          types.String `tfsdk:"id"`
	Country     types.String `tfsdk:"country_code"`
	Year        types.Int64  `tfsdk:"year"`
	WeekendDays types.Set    `tfsdk:"weekend_days"`
	ManualDays  types.Map    `tfsdk:"manual_days"`
	HasSource   types.Bool   `tfsdk:"has_source"`
	SourceDays  types.Map    `tfsdk:"source_days"`
	Revision    types.Int64  `tfsdk:"revision"`
}

func NewProductionCalendarYearResource() resource.Resource { return &productionCalendarYearResource{} }
func (*productionCalendarYearResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_production_calendar_year"
}
func (*productionCalendarYearResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{MarkdownDescription: "Manage the weekend pattern and all manual overrides for one production calendar year. Source synchronization remains independent.", Attributes: map[string]schema.Attribute{
		"id":           schema.StringAttribute{Computed: true, MarkdownDescription: "Stable country and year key, for example `RU/2028`."},
		"country_code": schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}, MarkdownDescription: "Existing country code of 2–16 characters. Start with an uppercase ASCII letter and use uppercase letters, digits, underscores or hyphens. Changing it replaces the resource."},
		"year":         schema.Int64Attribute{Required: true, Validators: []validator.Int64{integerRange{1, 9999}}, PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()}, MarkdownDescription: "Calendar year from 1 through 9999. Changing it replaces the resource."},
		"weekend_days": schema.SetAttribute{Required: true, ElementType: types.Int64Type, MarkdownDescription: "Complete set of weekday numbers from Monday (1) through Sunday (7). An empty set makes every weekday working in the base pattern. Null is invalid."},
		"manual_days":  schema.MapAttribute{Required: true, ElementType: types.StringType, MarkdownDescription: "Complete map from YYYY-MM-DD dates in this year to `working`, `non_working`, or `shortened`. Removing a date reveals the source or base pattern. An empty map retains ownership. Null is invalid."},
		"has_source":   schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether an independent source has supplied data for this year."},
		"source_days":  schema.MapAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "Read-only original date types from synchronization, including dates hidden by manual overrides. Empty without a source."},
		"revision":     schema.Int64Attribute{Computed: true, MarkdownDescription: "Year configuration revision used for conditional replacement and removal. Changes to hidden source dates also advance the revision."},
	}}
}
func (m productionYearModel) key() client.ProductionCalendarKey {
	return client.ProductionCalendarKey{Country: m.Country.ValueString(), Year: m.Year.ValueInt64()}
}
func yearID(key client.ProductionCalendarKey) string {
	return fmt.Sprintf("%s/%d", key.Country, key.Year)
}
func (m productionYearModel) input(ctx context.Context) (client.ManualCalendar, diag.Diagnostics) {
	in := client.ManualCalendar{WeekendDays: []int64{}, ManualDays: []client.ProductionDay{}}
	var dates map[string]string
	d := m.WeekendDays.ElementsAs(ctx, &in.WeekendDays, false)
	d.Append(m.ManualDays.ElementsAs(ctx, &dates, false)...)
	if d.HasError() {
		return in, d
	}
	slices.Sort(in.WeekendDays)
	for date, kind := range dates {
		in.ManualDays = append(in.ManualDays, client.ProductionDay{Date: date, Kind: kind})
	}
	slices.SortFunc(in.ManualDays, func(a, b client.ProductionDay) int { return strings.Compare(a.Date, b.Date) })
	if err := in.Validate(m.key()); err != nil {
		d.AddError("Invalid production calendar", err.Error())
	}
	return in, d
}
func (*productionCalendarYearResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m productionYearModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() || m.Country.IsUnknown() || m.Year.IsUnknown() || m.WeekendDays.IsUnknown() || m.ManualDays.IsUnknown() {
		return
	}
	for _, v := range m.WeekendDays.Elements() {
		if v.IsUnknown() {
			return
		}
	}
	for _, v := range m.ManualDays.Elements() {
		if v.IsUnknown() {
			return
		}
	}
	_, d := m.input(ctx)
	resp.Diagnostics.Append(d...)
}
func productionDayMap(ctx context.Context, days []client.ProductionDay) (types.Map, diag.Diagnostics) {
	m := make(map[string]string, len(days))
	for _, day := range days {
		m[day.Date] = day.Kind
	}
	return types.MapValueFrom(ctx, types.StringType, m)
}
func (r *productionCalendarYearResource) read(ctx context.Context, key client.ProductionCalendarKey, committed int64, state *tfsdk.State, d *diag.Diagnostics) {
	v, err := r.client.GetProductionCalendar(ctx, key)
	if err != nil {
		apiDiagnostic(d, "read production calendar year", err)
		return
	}
	if committed > 0 && (!v.HasManual || v.Revision != committed) {
		d.AddError("Production calendar changed after publication", "The direct read did not return the committed manual revision. Run a new plan before changing the year.")
		return
	}
	if !v.HasManual {
		state.RemoveResource(ctx)
		return
	}
	m := productionYearModel{ID: types.StringValue(yearID(key)), Country: types.StringValue(key.Country), Year: types.Int64Value(key.Year), HasSource: types.BoolValue(v.HasSource), Revision: types.Int64Value(v.Revision)}
	var ds diag.Diagnostics
	m.WeekendDays, ds = types.SetValueFrom(ctx, types.Int64Type, v.WeekendDays)
	d.Append(ds...)
	m.ManualDays, ds = productionDayMap(ctx, v.ManualDays)
	d.Append(ds...)
	m.SourceDays, ds = productionDayMap(ctx, v.SourceDays)
	d.Append(ds...)
	if !d.HasError() {
		d.Append(state.Set(ctx, m)...)
	}
}
func (r *productionCalendarYearResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m productionYearModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if !resp.Diagnostics.HasError() {
		r.read(ctx, m.key(), 0, &resp.State, &resp.Diagnostics)
	}
}
func (r *productionCalendarYearResource) save(ctx context.Context, p tfsdk.Plan, prior *productionYearModel, state *tfsdk.State, d *diag.Diagnostics) {
	var m productionYearModel
	d.Append(p.Get(ctx, &m)...)
	if d.HasError() {
		return
	}
	input, ds := m.input(ctx)
	d.Append(ds...)
	if d.HasError() {
		return
	}
	key := m.key()
	var revision int64
	if prior != nil {
		revision = prior.Revision.ValueInt64()
		if revision < 1 || key != prior.key() {
			d.AddError("Invalid production calendar state", "Refresh the existing country and year to obtain its own revision before replacing it.")
			return
		}
	}
	receipt, err := r.client.SaveProductionCalendar(ctx, key, revision, input)
	if receipt.Committed {
		// Preserve the known key and desired manual layer even when reading the
		// source requires a grant that was revoked after the write.
		m.ID = types.StringValue(yearID(key))
		m.Revision = types.Int64Null()
		if receipt.Revision > 0 {
			m.Revision = types.Int64Value(receipt.Revision)
		}
		m.SourceDays = types.MapNull(types.StringType)
		m.HasSource = types.BoolNull()
		d.Append(state.Set(ctx, m)...)
	}
	if err != nil {
		if api, ok := err.(*client.APIError); ok && api.StatusCode == 409 && api.Code == "calendar_year_already_exists" {
			d.AddError("Manual production calendar already exists", "Import "+yearID(key)+" before managing its manual settings.")
		} else {
			apiDiagnostic(d, "publish production calendar year", err)
		}
		return
	}
	if !d.HasError() {
		r.read(ctx, key, receipt.Revision, state, d)
	}
}
func (r *productionCalendarYearResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.save(ctx, req.Plan, nil, &resp.State, &resp.Diagnostics)
}
func (r *productionCalendarYearResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var prior productionYearModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if !resp.Diagnostics.HasError() {
		r.save(ctx, req.Plan, &prior, &resp.State, &resp.Diagnostics)
	}
}
func (r *productionCalendarYearResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m productionYearModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteProductionCalendar(ctx, m.key(), m.Revision.ValueInt64()); err != nil {
		apiDiagnostic(&resp.Diagnostics, "remove manual production calendar settings", err)
	}
}
func (*productionCalendarYearResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	country, raw, _ := strings.Cut(req.ID, "/")
	year, err := strconv.ParseInt(raw, 10, 64)
	key := client.ProductionCalendarKey{Country: country, Year: year}
	if err != nil || !key.Valid() || yearID(key) != req.ID {
		resp.Diagnostics.AddError("Invalid production calendar import ID", "Use COUNTRY/year, for example RU/2028.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("country_code"), country)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("year"), year)...)
}
