package provider_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

func TestTemporalTimezoneOnlyChangeInvalidatesPlannedRevisions(t *testing.T) {
	for _, kind := range []string{"primary", "override"} {
		for _, zone := range []string{"Europe/Moscow", "UTC"} {
			t.Run(kind+"/"+zone, func(t *testing.T) {
				primary := kind == "primary"
				r, values := declarationResource(primary), declarationValues(primary)
				values["starts_at"] = types.StringValue("2027-01-04T09:00:00")
				values["request_timezone"] = types.StringValue("Europe/Moscow")
				c, err := client.New("http://127.0.0.1:1", "fixture-token", client.WithTimezone(zone))
				if err != nil {
					t.Fatal(err)
				}
				var configured resource.ConfigureResponse
				r.(resource.ResourceWithConfigure).Configure(t.Context(), resource.ConfigureRequest{ProviderData: c}, &configured)
				var schema resource.SchemaResponse
				r.Schema(t.Context(), resource.SchemaRequest{}, &schema)
				state := valueState(t, schema.Schema, values)
				plan := resource.ModifyPlanResponse{Plan: tfsdk.Plan{Schema: schema.Schema, Raw: state.Raw}}
				r.(resource.ResourceWithModifyPlan).ModifyPlan(t.Context(), resource.ModifyPlanRequest{State: state, Plan: plan.Plan}, &plan)
				if plan.Diagnostics.HasError() {
					t.Fatal(plan.Diagnostics)
				}
				name := "revision"
				var revision types.Int64
				plan.Plan.GetAttribute(t.Context(), path.Root(name), &revision)
				if revision.IsUnknown() != (zone == "UTC") {
					t.Errorf("timezone-only change must invalidate %s; unchanged zone must retain it: %v", name, revision)
				}
			})
		}
	}
}
