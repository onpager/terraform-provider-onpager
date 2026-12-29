package provider_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	onpager "github.com/onpager/terraform-provider-onpager/internal/provider"
)

const directoryRequestKey = "6d2085c6-bc66-4a80-900d-537dfb0d06fc"

func TestDirectoryRequestCreateAndRefresh(t *testing.T) {
	for _, tc := range []struct {
		name   string
		ctor   func() resource.Resource
		values func() map[string]attr.Value
		body   string
	}{
		{"account", onpager.NewServiceAccountResource, iamAccountValues, fmt.Sprintf(`{"id":%q,"display_name":"Automation","owner_team_id":null,"active":true}`, fTeam)},
		{"group", onpager.NewGroupResource, groupValues, fmt.Sprintf(`{"id":%q,"key":"ops","name":"Operations","description":"Before","system":false,"revision":7}`, fTeam)},
		{"mapping", onpager.NewOIDCGroupMappingResource, groupMappingValues, fmt.Sprintf(`{"id":%q,"group_id":%q,"provider_slug":"primary","issuer":"https://idp.test","client_id":"onpager","external_key":" Ops ","revision":3}`, fService, fTeam)},
		{"user", onpager.NewUserResource, localUserValues, localUserView(true)},
	} {
		for _, mode := range []string{"success", "conflict", "deleted", "invalid", "unknown"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				r := tc.ctor()
				posts, gets := 0, 0
				s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
					switch q.Method {
					case "POST":
						posts++
						if q.Header.Get("Idempotency-Key") != directoryRequestKey {
							t.Error("wrong directory key")
						}
						if mode == "conflict" {
							w.WriteHeader(409)
							fmt.Fprint(w, `{"error":{"code":"idempotency_key_reused","message":"fixture-private"}}`)
							return
						}
						w.WriteHeader(201)
					case "GET":
						gets++
						if q.Header.Get("Idempotency-Key") != "" {
							t.Error("key on read")
						}
						if mode == "deleted" {
							w.WriteHeader(404)
							fmt.Fprint(w, `{"error":{"code":"not_found"}}`)
							return
						}
					default:
						t.Error("unexpected follow-up mutation")
					}
					fmt.Fprint(w, tc.body)
				})
				v := tc.values()
				v["request_id"] = types.StringValue(directoryRequestKey)
				if mode == "invalid" {
					v["request_id"] = types.StringValue("")
				}
				if mode == "unknown" {
					v["request_id"] = types.StringUnknown()
				}
				v["id"] = types.StringUnknown()
				plan := valueState(t, s, v)
				if tc.name == "user" {
					v["initial_password"] = types.StringValue("initial-password-only")
				}
				config := valueState(t, s, v)
				resp := resource.CreateResponse{State: tfsdk.State{Schema: s}}
				r.Create(t.Context(), resource.CreateRequest{Config: tfsdk.Config{Schema: s, Raw: config.Raw}, Plan: tfsdk.Plan{Schema: s, Raw: plan.Raw}}, &resp)
				if mode == "invalid" || mode == "unknown" {
					if !resp.Diagnostics.HasError() || posts+gets != 0 {
						t.Fatal("unresolved or empty key reached Control")
					}
					return
				}
				if posts != 1 {
					t.Fatal("missing or repeated create")
				}
				if mode == "conflict" {
					msg := fmt.Sprint(resp.Diagnostics)
					if !resp.Diagnostics.HasError() || !resp.State.Raw.IsNull() || gets != 0 || !strings.Contains(msg, "request_id") || strings.Contains(msg, "fixture-private") {
						t.Fatal("key conflict must be actionable and redacted")
					}
					return
				}
				if gets != 1 {
					t.Fatal("a keyed creation receipt needs a live detail read")
				}
				if mode == "deleted" {
					if !resp.Diagnostics.HasError() || tc.name != "user" && !resp.State.Raw.IsNull() {
						t.Fatal("stale receipt must not be adopted")
					}
					return
				}
				if resp.Diagnostics.HasError() {
					t.Fatal(resp.Diagnostics)
				}
				read := resource.ReadResponse{State: resp.State}
				r.Read(t.Context(), resource.ReadRequest{State: resp.State}, &read)
				var id types.String
				read.Diagnostics.Append(read.State.GetAttribute(t.Context(), path.Root("request_id"), &id)...)
				if read.Diagnostics.HasError() || id.ValueString() != directoryRequestKey {
					t.Fatal("refresh lost request_id", read.Diagnostics)
				}
				v = tc.values()
				v["request_id"] = types.StringValue("f4069619-aa99-4faf-ad89-825a1f2ebfc1")
				next := valueState(t, s, v)
				update := resource.UpdateResponse{State: read.State}
				r.Update(t.Context(), resource.UpdateRequest{State: read.State, Plan: tfsdk.Plan{Schema: s, Raw: next.Raw}}, &update)
				update.Diagnostics.Append(update.State.GetAttribute(t.Context(), path.Root("request_id"), &id)...)
				if update.Diagnostics.HasError() || !id.Equal(v["request_id"]) {
					t.Fatal("changing the next creation key should be local only", update.Diagnostics)
				}
			})
		}
	}
}

func TestDirectoryRequestRejectsStaleServiceAccountReceipt(t *testing.T) {
	r := onpager.NewServiceAccountResource()
	s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
		if q.Method == "POST" {
			w.WriteHeader(201)
		} else if q.Method != "GET" {
			t.Error("unexpected activation")
		}
		fmt.Fprintf(w, `{"id":%q,"display_name":"Automation","owner_team_id":null,"active":%t}`, fTeam, q.Method == "POST")
	})
	v := iamAccountValues()
	v["request_id"] = types.StringValue(directoryRequestKey)
	plan := valueState(t, s, v)
	resp := resource.CreateResponse{State: tfsdk.State{Schema: s}}
	r.Create(t.Context(), resource.CreateRequest{Plan: tfsdk.Plan{Schema: s, Raw: plan.Raw}}, &resp)
	if !resp.Diagnostics.HasError() || !resp.State.Raw.IsNull() {
		t.Fatal("historical account receipt was adopted")
	}
}

func TestDirectoryRequestReplacement(t *testing.T) {
	for _, tc := range []struct {
		field  string
		ctor   func() resource.Resource
		values func() map[string]attr.Value
	}{
		{"login", onpager.NewUserResource, localUserValues},
		{"key", onpager.NewGroupResource, groupValues},
		{"group_id", onpager.NewOIDCGroupMappingResource, groupMappingValues},
	} {
		t.Run(tc.field, func(t *testing.T) {
			s := configuredResource(t, tc.ctor(), nil)
			v := tc.values()
			v["request_id"] = types.StringValue(directoryRequestKey)
			old := valueState(t, s, v)
			original := v[tc.field].(types.String)
			for _, id := range []types.String{types.StringValue(directoryRequestKey), types.StringNull(), types.StringValue(fService), types.StringUnknown()} {
				v[tc.field] = types.StringValue(fService)
				v["request_id"] = id
				next := valueState(t, s, v)
				req := planmodifier.StringRequest{State: old, Plan: tfsdk.Plan{Schema: s, Raw: next.Raw}, StateValue: original, PlanValue: v[tc.field].(types.String), Path: path.Root(tc.field)}
				resp := planmodifier.StringResponse{PlanValue: req.PlanValue}
				for _, m := range s.Attributes[tc.field].(schema.StringAttribute).PlanModifiers {
					m.PlanModifyString(t.Context(), req, &resp)
				}
				if !resp.RequiresReplace || resp.Diagnostics.HasError() != (id.ValueString() == directoryRequestKey) {
					t.Fatalf("replacement with request_id %v: %v", id, resp.Diagnostics)
				}
			}
		})
	}
}
