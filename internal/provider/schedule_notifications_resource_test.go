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
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	onpager "github.com/onpager/terraform-provider-onpager/internal/provider"
)

const emptyNotifications = `{"revision":1,"oncall_channel_ids":[],"zone":"UTC","time":"17:00","weekday":5,"tomorrow":false,"week":false,"gaps_only":false,"minimum":1,"coverage":"rotations"}`

func notificationsValues() map[string]attr.Value {
	return map[string]attr.Value{
		"id": types.StringValue(fTeam + "/" + fService), "team_id": types.StringValue(fTeam), "schedule_id": types.StringValue(fService),
		"revision": types.Int64Value(7), "zone": types.StringValue("Asia/Yekaterinburg"), "time": types.StringValue("01:15"),
		"weekday": types.Int64Value(0), "tomorrow": types.BoolValue(true), "week": types.BoolValue(false),
		"gaps_only": types.BoolValue(true), "minimum": types.Int64Value(2), "coverage": types.StringValue("always"),
		"oncall_channel_ids": types.SetValueMust(types.StringType, []attr.Value{types.StringValue(fOtherTeam)}),
		"reviewer_ids":       types.SetValueMust(types.StringType, []attr.Value{types.StringValue(fTeam)}),
	}
}

func TestScheduleNotificationsIndependentCASAndCleanup(t *testing.T) {
	r := onpager.NewScheduleNotificationsResource()
	calls := 0
	s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
		calls++
		if q.URL.RequestURI() != "/v1/teams/"+fTeam+"/schedules/"+fService+"/notifications" {
			t.Errorf("unexpected schedule request %s", q.URL)
		}
		if calls == 1 {
			if q.Method != http.MethodGet {
				t.Error("create must observe this section first")
			}
			w.Header().Set("ETag", `"1"`)
			io.WriteString(w, emptyNotifications)
			return
		}
		var payload map[string]json.RawMessage
		if err := json.NewDecoder(q.Body).Decode(&payload); err != nil {
			t.Error(err)
			return
		}
		if q.Method != http.MethodPut || q.Header.Get("If-Match") != fmt.Sprintf(`"%d"`, calls-1) || payload["revision"] != nil {
			t.Errorf("incorrect CAS %s %s", q.Method, q.Header.Get("If-Match"))
		}
		if string(payload["time"]) != `"01:15"` || string(payload["weekday"]) != "0" || string(payload["zone"]) != `"Asia/Yekaterinburg"` {
			t.Error("stored send clock was changed")
		}
		if calls == 4 {
			if string(payload["oncall_channel_ids"]) != "[]" || payload["reviewer_ids"] != nil ||
				string(payload["tomorrow"]) != "false" || string(payload["week"]) != "false" {
				t.Errorf("retained recipients or active notifications %#v", payload)
			}
		} else if string(payload["oncall_channel_ids"]) != `["`+fOtherTeam+`"]` ||
			string(payload["reviewer_ids"]) != `["`+fTeam+`"]` || string(payload["tomorrow"]) != "true" ||
			string(payload["week"]) != fmt.Sprint(calls == 3) {
			t.Error("missing or stale settings in full replacement")
		}
		w.Header().Set("ETag", fmt.Sprintf(`"%d"`, calls))
		payload["revision"] = json.RawMessage(fmt.Sprint(calls))
		json.NewEncoder(w).Encode(payload)
	})
	v := notificationsValues()
	v["id"], v["revision"] = types.StringUnknown(), types.Int64Unknown()
	p := valueState(t, s, v)
	create := resource.CreateResponse{State: tfsdk.State{Schema: s}}
	r.Create(t.Context(), resource.CreateRequest{Plan: tfsdk.Plan{Schema: s, Raw: p.Raw}}, &create)
	expected := notificationsValues()
	expected["revision"] = types.Int64Value(2)
	if create.Diagnostics.HasError() || !create.State.Raw.Equal(valueState(t, s, expected).Raw) {
		t.Fatalf("create state %v, %v", create.State.Raw, create.Diagnostics)
	}
	v["week"] = types.BoolValue(true)
	p = valueState(t, s, v)
	update := resource.UpdateResponse{State: create.State}
	r.Update(t.Context(), resource.UpdateRequest{State: create.State, Plan: tfsdk.Plan{Schema: s, Raw: p.Raw}}, &update)
	expected["week"], expected["revision"] = types.BoolValue(true), types.Int64Value(3)
	if update.Diagnostics.HasError() || !update.State.Raw.Equal(valueState(t, s, expected).Raw) {
		t.Fatalf("update state %v, %v", update.State.Raw, update.Diagnostics)
	}
	var destroy resource.DeleteResponse
	r.Delete(t.Context(), resource.DeleteRequest{State: update.State}, &destroy)
	if destroy.Diagnostics.HasError() || calls != 4 {
		t.Fatalf("cleanup calls=%d, %v", calls, destroy.Diagnostics)
	}
}

func TestScheduleNotificationsCreateProtectsExistingSelections(t *testing.T) {
	for _, key := range []string{"oncall_channel_ids", "reviewer_ids"} {
		r := onpager.NewScheduleNotificationsResource()
		calls := 0
		s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
			calls++
			if q.Method != http.MethodGet {
				t.Error("changed an unowned selection")
			}
			w.Header().Set("ETag", `"7"`)
			body := map[string]any{"revision": 7, "zone": "UTC", "time": "18:00", "weekday": 0, "week": false, "tomorrow": false, "gaps_only": false, "minimum": 1, "coverage": "always", "oncall_channel_ids": []string{}}
			body[key] = []string{fTeam}
			json.NewEncoder(w).Encode(body)
		})
		p := valueState(t, s, notificationsValues())
		create := resource.CreateResponse{State: tfsdk.State{Schema: s}}
		r.Create(t.Context(), resource.CreateRequest{Plan: tfsdk.Plan{Schema: s, Raw: p.Raw}}, &create)
		if !create.Diagnostics.HasError() || calls != 1 || !create.State.Raw.IsNull() {
			t.Fatalf("unowned %s was adopted or overwritten", key)
		}
	}
}

func TestScheduleNotificationsImportAndRefreshUseDirectRead(t *testing.T) {
	r := onpager.NewScheduleNotificationsResource()
	calls := 0
	s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
		calls++
		if q.Method != http.MethodGet || q.URL.RequestURI() != "/v1/teams/"+fTeam+"/schedules/"+fService+"/notifications" {
			t.Errorf("unexpected request %s %s", q.Method, q.URL)
		}
		if calls == 1 {
			w.Header().Set("ETag", `"1"`)
			io.WriteString(w, emptyNotifications)
			return
		}
		w.Header().Set("ETag", `"7"`)
		io.WriteString(w, `{"revision":7,"zone":"Asia/Yekaterinburg","time":"01:15","weekday":0,"tomorrow":true,"week":false,"gaps_only":true,"minimum":2,"coverage":"always","oncall_channel_ids":["`+fOtherTeam+`"],"reviewer_ids":["`+fTeam+`"],"local_send":{"time":"20:15","weekday":6}}`)
	})
	for _, id := range []string{fTeam, fTeam + "/bad", fTeam + "/" + fService + "/extra", fTeam + "/" + fService} {
		imp := resource.ImportStateResponse{State: tfsdk.State{Schema: s}}
		r.(resource.ResourceWithImportState).ImportState(t.Context(), resource.ImportStateRequest{ID: id}, &imp)
		if id != fTeam+"/"+fService {
			if !imp.Diagnostics.HasError() {
				t.Fatalf("accepted invalid import %s", id)
			}
			continue
		}
		read := resource.ReadResponse{State: imp.State}
		r.Read(t.Context(), resource.ReadRequest{State: imp.State}, &read)
		var reviewers types.Set
		read.Diagnostics.Append(read.State.GetAttribute(t.Context(), path.Root("reviewer_ids"), &reviewers)...)
		if imp.Diagnostics.HasError() || read.Diagnostics.HasError() || reviewers.IsNull() || len(reviewers.Elements()) != 0 || read.State.Raw.IsNull() {
			t.Fatalf("lost initial settings %v %v", imp.Diagnostics, read.Diagnostics)
		}
		r.Read(t.Context(), resource.ReadRequest{State: read.State}, &read)
		if read.Diagnostics.HasError() || !read.State.Raw.Equal(valueState(t, s, notificationsValues()).Raw) || calls != 2 {
			t.Fatalf("did not refresh actual settings %v, %v", read.State.Raw, read.Diagnostics)
		}
	}
}

func TestScheduleNotificationsFailuresPreserveStateAndAvoidReplay(t *testing.T) {
	for _, status := range []int{200, 403, 404, 409, 412, 422, 500} {
		r := onpager.NewScheduleNotificationsResource()
		calls := 0
		s := configuredResource(t, r, func(w http.ResponseWriter, q *http.Request) {
			calls++
			if calls > 1 && (q.Method != http.MethodPut || q.Header.Get("If-Match") != `"7"`) {
				t.Error("write used a fresh revision or unexpected endpoint")
			}
			w.Header().Set("ETag", `"8"`)
			w.WriteHeader(status)
			io.WriteString(w, `{"revision":8}`)
		})
		state := valueState(t, s, notificationsValues())
		read := resource.ReadResponse{State: state}
		r.Read(t.Context(), resource.ReadRequest{State: state}, &read)
		if !read.Diagnostics.HasError() || !read.State.Raw.Equal(state.Raw) {
			t.Fatalf("HTTP %d read lost state", status)
		}
		v := notificationsValues()
		v["minimum"] = types.Int64Value(3)
		p := valueState(t, s, v)
		update := resource.UpdateResponse{State: state}
		r.Update(t.Context(), resource.UpdateRequest{State: state, Plan: tfsdk.Plan{Schema: s, Raw: p.Raw}}, &update)
		expected := state
		if status == http.StatusOK {
			v["revision"] = types.Int64Value(8)
			expected = valueState(t, s, v)
		}
		if !update.Diagnostics.HasError() || !update.State.Raw.Equal(expected.Raw) {
			t.Fatalf("HTTP %d update lost saved or committed settings: %v", status, update.State.Raw)
		}
		var destroy resource.DeleteResponse
		r.Delete(t.Context(), resource.DeleteRequest{State: state}, &destroy)
		if !destroy.Diagnostics.HasError() || calls != 3 {
			t.Fatalf("HTTP %d incorrectly cleared or replayed, calls=%d", status, calls)
		}
	}
}

func TestScheduleNotificationsInvalidPlanDoesNotWrite(t *testing.T) {
	r := onpager.NewScheduleNotificationsResource()
	s := configuredResource(t, r, func(http.ResponseWriter, *http.Request) { t.Error("invalid plan made a request") })
	for key, bad := range map[string]attr.Value{
		"team_id": types.StringValue(fOtherTeam), "schedule_id": types.StringUnknown(), "tomorrow": types.BoolNull(),
		"week": types.BoolUnknown(), "zone": types.StringValue("Local"), "time": types.StringValue("1:00"),
		"weekday": types.Int64Value(7), "minimum": types.Int64Value(0), "coverage": types.StringValue("invalid"),
		"oncall_channel_ids": types.SetValueMust(types.StringType, nil),
		"reviewer_ids":       types.SetValueMust(types.StringType, []attr.Value{types.StringUnknown()}),
	} {
		v := notificationsValues()
		v[key] = bad
		p := valueState(t, s, v)
		resp := resource.CreateResponse{State: tfsdk.State{Schema: s}}
		r.Create(t.Context(), resource.CreateRequest{Plan: tfsdk.Plan{Schema: s, Raw: p.Raw}}, &resp)
		if !resp.Diagnostics.HasError() {
			t.Fatalf("accepted invalid %s", key)
		}
	}
}
