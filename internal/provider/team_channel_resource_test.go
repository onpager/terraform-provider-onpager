package provider_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	onpager "github.com/onpager/terraform-provider-onpager/internal/provider"
)

const channelPath = "/v1/teams/" + fTeam + "/channels/" + fService

func channelState(t *testing.T, s schema.Schema, chat string, oncall bool) tfsdk.State {
	t.Helper()
	addressType := s.Attributes["address"].GetType().(types.ObjectType)
	scopeType := addressType.AttrTypes["scope"].(types.ObjectType)
	scope := types.ObjectValueMust(scopeType.AttrTypes, map[string]attr.Value{"kind": types.StringValue("bot_account"), "id": types.StringValue("13")})
	address := types.ObjectValueMust(addressType.AttrTypes, map[string]attr.Value{
		"bot_id": types.StringValue(fOtherTeam), "scope": scope, "chat_id": types.StringValue(chat), "kind": types.StringValue("chat"), "topic_id": types.StringNull(),
	})
	return valueState(t, s, map[string]attr.Value{
		"team_id": types.StringValue(fTeam), "id": types.StringValue(fService), "address": address,
		"alerts": types.BoolValue(false), "oncall": types.BoolValue(oncall), "label": types.StringNull(), "revision": types.Int64Value(4),
		"bot_name": types.StringValue("Bot"), "messenger": types.StringValue("telegram"), "display_name": types.StringValue("Fixture"), "audience": types.StringValue("group"), "availability": types.StringValue("available"),
	})
}

func TestTeamChannelReadRetainsOnFailure(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		absent bool
	}{
		{200, `{"id":"` + fService + `","team_id":"` + fTeam + `","revision":4,"oncall":false,"alerts":false}`, false},
		{403, `{"error":{"code":"forbidden"}}`, false}, {404, "", false}, {404, `{"error":{"code":"not_found"}}`, true},
	} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			r := onpager.NewTeamChannelResource()
			s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
				if q.Method != "GET" || q.URL.RequestURI() != channelPath {
					t.Error("unexpected request during refresh")
				}
				w.Header().Set("ETag", `"4"`)
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			})
			old := channelState(t, s, "-19", true)
			resp := resource.ReadResponse{State: old}
			r.Read(t.Context(), resource.ReadRequest{State: old}, &resp)
			if resp.Diagnostics.HasError() == tc.absent || resp.State.Raw.IsNull() != tc.absent || !tc.absent && !old.Raw.Equal(resp.State.Raw) {
				t.Error(resp.Diagnostics)
			}
		})
	}
}

func TestTeamChannelUpdate(t *testing.T) {
	for _, tc := range []struct {
		status int
		chat   string
	}{{403, "-19"}, {409, "-21"}, {412, "-19"}, {200, "-21"}} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			r := onpager.NewTeamChannelResource()
			s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
				if q.Method != "PUT" || q.URL.RequestURI() != channelPath || q.Header.Get("If-Match") != `"4"` || q.Header.Get("Idempotency-Key") == "" {
					t.Error("unexpected write")
				}
				var body map[string]any
				if json.NewDecoder(q.Body).Decode(&body) != nil {
					t.Error("missing body")
				}
				_, addr := body["address"]
				_, label := body["label"]
				if addr != (tc.chat != "-19") || !label || body["label"] != nil || body["oncall"] != false || body["alerts"] != false {
					t.Error("bad channel declaration")
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, `{}`)
			})
			old := channelState(t, s, "-19", true)
			plan := channelState(t, s, tc.chat, false)
			resp := resource.UpdateResponse{State: old}
			r.Update(t.Context(), resource.UpdateRequest{State: old, Plan: tfsdk.Plan{Schema: s, Raw: plan.Raw}}, &resp)
			if !resp.Diagnostics.HasError() {
				t.Fatal("expected diagnostic")
			}
			if tc.status != 200 {
				if !resp.State.Raw.Equal(old.Raw) {
					t.Error("rejected update changed state")
				}
			} else {
				var id, chat types.String
				var rev types.Int64
				for key, dst := range map[string]any{"id": &id, "revision": &rev} {
					if d := resp.State.GetAttribute(t.Context(), path.Root(key), dst); d.HasError() {
						t.Fatal(d)
					}
				}
				d := resp.State.GetAttribute(t.Context(), path.Root("address").AtName("chat_id"), &chat)
				if d.HasError() || id.ValueString() != fService || !rev.IsNull() || chat.ValueString() != tc.chat {
					t.Fatal("missing committed state")
				}
			}
		})
	}
}
