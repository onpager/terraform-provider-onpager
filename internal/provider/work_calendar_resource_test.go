package provider_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	onpager "github.com/onpager/terraform-provider-onpager/internal/provider"
)

var calendarIntervalType = types.ObjectType{AttrTypes: map[string]attr.Type{"start": types.StringType, "end": types.StringType}}
var calendarClockTypes = map[string]attr.Type{"start_time": types.StringType, "duration_seconds": types.Int64Type}

func calendarScheduleValue(weekend bool, windows ...[2]string) types.Map {
	days := []string{"MO", "TU", "WE", "TH", "FR", "SA", "SU"}
	if weekend {
		days = days[5:]
	}
	values := map[string]attr.Value{}
	for _, day := range days {
		values[day] = types.ListValueMust(calendarIntervalType, []attr.Value{})
	}
	var intervals []attr.Value
	for _, w := range windows {
		intervals = append(intervals, types.ObjectValueMust(calendarIntervalType.AttrTypes, map[string]attr.Value{"start": types.StringValue(w[0]), "end": types.StringValue(w[1])}))
	}
	if len(intervals) > 0 {
		values[days[0]] = types.ListValueMust(calendarIntervalType, intervals)
	}
	return types.MapValueMust(types.ListType{ElemType: calendarIntervalType}, values)
}
func workCalendarValues() map[string]attr.Value {
	return map[string]attr.Value{"id": types.StringValue(fService), "team_id": types.StringValue(fTeam), "name": types.StringValue("Work"), "revision": types.Int64Value(7), "aggregate_revision": types.Int64Value(99), "calendar_zone": types.StringValue("Europe/Berlin"), "shorten_minutes": types.Int64Value(60), "base_schedule": calendarScheduleValue(false, [2]string{"09:00", "17:00"}), "working_weekend_schedule": calendarScheduleValue(true), "inherit_production_calendar": types.BoolValue(false), "production_country_code": types.StringValue("RU")}
}

const calendarSettingsFixture = `{"name":"Work","calendar_zone":"Europe/Berlin","shorten_minutes":60,"base_schedule":{"MO":[{"start":"09:00","end":"17:00"}],"TU":[],"WE":[],"TH":[],"FR":[],"SA":[],"SU":[]},"working_weekend_schedule":{"SA":[],"SU":[]},"inherit_production_calendar":false,"production_country_code":"RU"}`

func calendarSettingsReply(w http.ResponseWriter, retired bool) {
	w.Header().Set("ETag", `"7"`)
	fmt.Fprintf(w, `{"id":%q,"team_id":%q,"revision":7,"aggregate_revision":99,"retired":%t,"configuration":%s}`, fService, fTeam, retired, calendarSettingsFixture)
}

func TestWorkCalendarReadAndArchiveFailureState(t *testing.T) {
	for _, status := range []int{403, 404, 409, 412, 200} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			r := onpager.NewWorkCalendarResource()
			s := configuredResource(t, r, func(w http.ResponseWriter, req *http.Request) {
				if req.URL.RequestURI() != "/v1/teams/"+fTeam+"/work-calendars/"+fService+"/declaration" {
					t.Fatal("unexpected collection read")
				}
				if status == 200 {
					calendarSettingsReply(w, false)
				} else {
					w.WriteHeader(status)
					fmt.Fprint(w, `{"error":{"code":"not_found"}}`)
				}
			})
			state := valueState(t, s, workCalendarValues())
			resp := resource.ReadResponse{State: state}
			r.Read(t.Context(), resource.ReadRequest{State: state}, &resp)
			if status == 404 {
				if !resp.State.Raw.IsNull() {
					t.Fatal("confirmed absence retained")
				}
				return
			}
			if resp.State.Raw.IsNull() {
				t.Fatal("failure removed state")
			}
			if (status != 200) != resp.Diagnostics.HasError() {
				t.Fatal(resp.Diagnostics)
			}
		})
	}
}
func TestWorkCalendarRetiredDefinitionIsLogicalAbsence(t *testing.T) {
	r := onpager.NewWorkCalendarResource()
	s := configuredResource(t, r, func(w http.ResponseWriter, req *http.Request) {
		calendarSettingsReply(w, true)
	})
	state := valueState(t, s, workCalendarValues())
	resp := resource.ReadResponse{State: state}
	r.Read(t.Context(), resource.ReadRequest{State: state}, &resp)
	if !resp.State.Raw.IsNull() || resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
}
func TestWorkCalendarDeleteConflictRetainsStateAndUsesOwnRevision(t *testing.T) {
	for _, status := range []int{403, 409, 412} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			r := onpager.NewWorkCalendarResource()
			calls := 0
			s := configuredResource(t, r, func(w http.ResponseWriter, req *http.Request) {
				calls++
				if req.Method != "DELETE" || req.Header.Get("If-Match") != `"7"` {
					t.Fatal("wrong deletion/version")
				}
				w.WriteHeader(status)
				fmt.Fprint(w, `{"error":{"code":"calendar_in_use"}}`)
			})
			state := valueState(t, s, workCalendarValues())
			resp := resource.DeleteResponse{State: state}
			r.Delete(t.Context(), resource.DeleteRequest{State: state}, &resp)
			if !resp.Diagnostics.HasError() || resp.State.Raw.IsNull() || calls != 1 {
				t.Fatal("failed archive abandoned or retried")
			}
		})
	}
}
func TestWorkCalendarCompositeImport(t *testing.T) {
	for _, entry := range []bool{false, true} {
		var r resource.Resource = onpager.NewWorkCalendarResource()
		id := fTeam + "/" + fService
		if entry {
			r = onpager.NewWorkCalendarEntryResource()
			id += "/" + fOtherTeam
		}
		var sr resource.SchemaResponse
		r.Schema(t.Context(), resource.SchemaRequest{}, &sr)
		resp := resource.ImportStateResponse{}
		resp.State.Schema = sr.Schema
		resp.State.Raw = tftypes.NewValue(sr.Schema.Type().TerraformType(t.Context()), nil)
		r.(resource.ResourceWithImportState).ImportState(t.Context(), resource.ImportStateRequest{ID: id}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatal(resp.Diagnostics)
		}
		var got types.String
		resp.State.GetAttribute(t.Context(), path.Root("id"), &got)
		if !strings.HasSuffix(id, got.ValueString()) {
			t.Fatal("wrong UUID import")
		}
	}
}

func workCalendarEntryValues() map[string]attr.Value {
	return map[string]attr.Value{"id": types.StringValue(fOtherTeam), "team_id": types.StringValue(fTeam), "calendar_id": types.StringValue(fService), "revision": types.Int64Value(13), "calendar_zone": types.StringValue("Europe/Berlin"), "name": types.StringValue("Exception"), "effect": types.StringValue("working"), "rule_type": types.StringValue("date"), "start_date": types.StringValue("2027-05-01"), "end_date": types.StringNull(), "starts_at": types.StringNull(), "ends_at": types.StringNull(), "weekdays": types.SetNull(types.StringType), "month": types.Int64Null(), "day": types.Int64Null(), "clock": types.ObjectNull(calendarClockTypes)}
}
func TestWorkCalendarEntryReadErrorsAndOwnDeleteRevision(t *testing.T) {
	for _, status := range []int{403, 404, 409, 412} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			r := onpager.NewWorkCalendarEntryResource()
			s := configuredResource(t, r, func(w http.ResponseWriter, req *http.Request) {
				want := "/v1/teams/" + fTeam + "/work-calendars/" + fService + "/entries/" + fOtherTeam
				if req.Method == "GET" {
					want += "/declaration"
				}
				if req.URL.RequestURI() != want {
					t.Fatal("not direct scoped entry URL")
				}
				if req.Method == "DELETE" && req.Header.Get("If-Match") != `"13"` {
					t.Fatal("entry deletion used parent revision")
				}
				w.WriteHeader(status)
				fmt.Fprint(w, `{"error":{"code":"not_found"}}`)
			})
			state := valueState(t, s, workCalendarEntryValues())
			read := resource.ReadResponse{State: state}
			r.Read(t.Context(), resource.ReadRequest{State: state}, &read)
			if (status == 404) != read.State.Raw.IsNull() {
				t.Fatal("only confirmed absence may remove entry")
			}
			if (status != 404) != read.Diagnostics.HasError() {
				t.Fatal(read.Diagnostics)
			}
			deleted := resource.DeleteResponse{State: state}
			r.Delete(t.Context(), resource.DeleteRequest{State: state}, &deleted)
			if (status != 404) != deleted.Diagnostics.HasError() {
				t.Fatal(deleted.Diagnostics)
			}
		})
	}
}

func TestWorkCalendarConfigValidatesBeforeRemoteWrites(t *testing.T) {
	r := onpager.NewWorkCalendarResource()
	v, ok := r.(resource.ResourceWithValidateConfig)
	if !ok {
		t.Fatal("calendar must validate typed configuration before remote writes")
	}
	var sr resource.SchemaResponse
	r.Schema(t.Context(), resource.SchemaRequest{}, &sr)
	values := workCalendarValues()
	values["base_schedule"] = calendarScheduleValue(false, [2]string{"17:00", "09:00"})
	state := valueState(t, sr.Schema, values)
	var resp resource.ValidateConfigResponse
	v.ValidateConfig(t.Context(), resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: sr.Schema, Raw: state.Raw}}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("backwards interval accepted")
	}
}

func TestWorkCalendarEntryUpdateFailureRetainsState(t *testing.T) {
	for _, status := range []int{403, 409, 412} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			r := onpager.NewWorkCalendarEntryResource()
			calls := 0
			s := configuredResource(t, r, func(w http.ResponseWriter, req *http.Request) {
				calls++
				if req.Method != "PUT" || req.Header.Get("If-Match") != `"13"` {
					t.Fatal("wrong entry replace/revision")
				}
				w.WriteHeader(status)
				if status == 409 {
					fmt.Fprint(w, `{"error":{"code":"calendar_zone_mismatch"}}`)
				} else {
					fmt.Fprint(w, `{"error":{"code":"revision_mismatch"}}`)
				}
			})
			state := valueState(t, s, workCalendarEntryValues())
			values := workCalendarEntryValues()
			values["name"] = types.StringValue("Changed")
			plan := valueState(t, s, values)
			resp := resource.UpdateResponse{State: state}
			r.Update(t.Context(), resource.UpdateRequest{State: state, Plan: tfsdk.Plan{Schema: s, Raw: plan.Raw}}, &resp)
			if !resp.Diagnostics.HasError() || resp.State.Raw.IsNull() || calls != 1 {
				t.Fatal("failed replace retried or removed state")
			}
			var name types.String
			resp.State.GetAttribute(t.Context(), path.Root("name"), &name)
			if status == 409 && !strings.Contains(resp.Diagnostics[0].Detail(), "calendar_zone_mismatch") {
				t.Fatal("missing zone conflict details")
			}
			if name.ValueString() != "Exception" {
				t.Fatal("failed update saved desired values")
			}
		})
	}
}

func TestWorkCalendarCountryConfigurationRequiresCanonicalCode(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value types.String
		valid bool
	}{
		{"lowercase", types.StringValue("ru"), false},
		{"padded", types.StringValue(" RU "), false},
		{"empty", types.StringValue(""), false},
		{"single character", types.StringValue("R"), false},
		{"too long", types.StringValue("ABCDEFGHIJKLMNOPQ"), false},
		{"punctuation", types.StringValue("RU!"), false},
		{"digit prefix", types.StringValue("1RU"), false},
		{"builtin", types.StringValue("RU"), true},
		{"custom", types.StringValue("CUSTOM_1-REGION"), true},
		{"omitted default", types.StringNull(), true},
		{"unknown default", types.StringUnknown(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := onpager.NewWorkCalendarResource()
			var sr resource.SchemaResponse
			r.Schema(t.Context(), resource.SchemaRequest{}, &sr)
			values := workCalendarValues()
			values["production_country_code"] = tc.value
			state := valueState(t, sr.Schema, values)
			var resp resource.ValidateConfigResponse
			r.(resource.ResourceWithValidateConfig).ValidateConfig(t.Context(), resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: sr.Schema, Raw: state.Raw}}, &resp)
			if tc.valid == resp.Diagnostics.HasError() {
				t.Fatalf("canonical country validity %t: %v", tc.valid, resp.Diagnostics)
			}
		})
	}
}

func TestWorkCalendarRejectsNoncanonicalCountryBeforeWrites(t *testing.T) {
	for _, code := range []string{"ru", " RU ", ""} {
		t.Run(fmt.Sprintf("%q", code), func(t *testing.T) {
			r := onpager.NewWorkCalendarResource()
			writes := 0
			s := configuredResource(t, r, func(w http.ResponseWriter, req *http.Request) { writes++; w.WriteHeader(500) })
			values := workCalendarValues()
			values["production_country_code"] = types.StringValue(code)
			state := valueState(t, s, values)
			create := resource.CreateResponse{State: tfsdk.State{Schema: s}}
			r.Create(t.Context(), resource.CreateRequest{Plan: tfsdk.Plan{Schema: s, Raw: state.Raw}}, &create)
			update := resource.UpdateResponse{State: state}
			r.Update(t.Context(), resource.UpdateRequest{State: state, Plan: tfsdk.Plan{Schema: s, Raw: state.Raw}}, &update)
			if !create.Diagnostics.HasError() || !update.Diagnostics.HasError() || writes != 0 {
				t.Fatalf("noncanonical country reached HTTP: writes=%d create=%v update=%v", writes, create.Diagnostics, update.Diagnostics)
			}
		})
	}
}

func temporalTestPrivate(response any) {
	field := reflect.ValueOf(response).Elem().FieldByName("Private")
	field.Set(reflect.New(field.Type().Elem()))
}
func TestWorkCalendarDeclarationSchema(t *testing.T) {
	for _, r := range []resource.Resource{onpager.NewWorkCalendarResource(), onpager.NewWorkCalendarEntryResource()} {
		var resp resource.SchemaResponse
		r.Schema(t.Context(), resource.SchemaRequest{}, &resp)
		if zone, ok := resp.Schema.Attributes["calendar_zone"]; !ok || !zone.IsRequired() || resp.Schema.Attributes["request_timezone"] != nil {
			t.Fatal("calendar declarations require their own explicit calendar_zone and no request_timezone")
		}
	}
}

func TestWorkCalendarDeclarationMutationState(t *testing.T) {
	for _, entry := range []bool{false, true} {
		t.Run(fmt.Sprint(entry), func(t *testing.T) {
			r := onpager.NewWorkCalendarResource()
			values := workCalendarValues()
			prefix := "/v1/teams/" + fTeam + "/work-calendars"
			id, rev, config := fService, 7, calendarSettingsFixture
			if entry {
				r = onpager.NewWorkCalendarEntryResource()
				values = workCalendarEntryValues()
				values["rule_type"] = types.StringValue("yearly")
				values["start_date"] = types.StringNull()
				values["month"] = types.Int64Value(3)
				values["day"] = types.Int64Value(31)
				values["clock"] = types.ObjectValueMust(calendarClockTypes, map[string]attr.Value{"start_time": types.StringValue("10:00:00"), "duration_seconds": types.Int64Value(3600)})
				prefix += "/" + fService + "/entries"
				id, rev, config = fOtherTeam, 13, `{"name":"Exception","calendar_zone":"Europe/Berlin","rule_type":"yearly","effect":"working","month":3,"day":31,"clock":{"start_time":"10:00:00","duration_seconds":3600}}`
			}
			calls := 0
			s := configuredResource(t, r, func(w http.ResponseWriter, req *http.Request) {
				calls++
				uri, method, tag := prefix+"/declaration", "POST", ""
				if calls == 2 {
					uri, method, tag = prefix+"/"+id+"/declaration", "PUT", fmt.Sprintf(`"%d"`, rev)
				}
				if calls > 2 || req.URL.RequestURI() != uri || req.Method != method || req.Header.Get("If-Match") != tag {
					t.Errorf("unexpected %s %s tag %q", req.Method, req.URL, req.Header.Get("If-Match"))
				}
				var want, got map[string]any
				if json.Unmarshal([]byte(config), &want) != nil || json.NewDecoder(req.Body).Decode(&got) != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("wrong declaration %#v", got)
				}
				w.Header().Set("ETag", fmt.Sprintf(`"%d"`, rev))
				if calls == 1 {
					w.WriteHeader(201)
				}
				if entry {
					fmt.Fprintf(w, `{"id":%q,"calendar_id":%q,"revision":13,"aggregate_revision":99,"calendar_retired":false,"configuration":%s}`, id, fService, config)
				} else {
					calendarSettingsReply(w, false)
				}
			})
			state := valueState(t, s, values)
			plan := tfsdk.Plan{Schema: s, Raw: state.Raw}
			create := resource.CreateResponse{State: tfsdk.State{Schema: s}}
			r.Create(t.Context(), resource.CreateRequest{Plan: plan}, &create)
			if create.Diagnostics.HasError() || !create.State.Raw.Equal(state.Raw) {
				t.Fatalf("create state: %v %v", create.Diagnostics, create.State.Raw)
			}
			update := resource.UpdateResponse{State: state}
			r.Update(t.Context(), resource.UpdateRequest{State: state, Plan: plan}, &update)
			if update.Diagnostics.HasError() || !update.State.Raw.Equal(state.Raw) || calls != 2 {
				t.Fatalf("identical PUT changed state or re-read: %v %v", update.Diagnostics, update.State.Raw)
			}
		})
	}
}

func TestWorkCalendarEntryReadPreservesOffsetAndDetectsZoneAndClockDrift(t *testing.T) {
	r := onpager.NewWorkCalendarEntryResource()
	start := "2027-01-01T00:00:00.123456Z"
	s := configuredResource(t, r, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("ETag", `"13"`)
		fmt.Fprintf(w, `{"id":%q,"calendar_id":%q,"revision":13,"aggregate_revision":99,"calendar_retired":false,"configuration":{"calendar_zone":"UTC","rule_type":"datetime_interval","name":"Exception","effect":"working","starts_at":%q,"ends_at":"2027-01-01T01:00:00Z"}}`, fOtherTeam, fService, start)
	})
	values := workCalendarEntryValues()
	values["rule_type"] = types.StringValue("datetime_interval")
	values["start_date"] = types.StringNull()
	values["starts_at"] = types.StringValue("2027-01-01T05:00:00.123456+05:00")
	values["ends_at"] = types.StringValue("2027-01-01T06:00:00+05:00")
	state := valueState(t, s, values)
	for _, changed := range []bool{false, true} {
		if changed {
			start = "2027-01-01T00:00:00.123457Z"
		}
		read := resource.ReadResponse{State: state}
		r.Read(t.Context(), resource.ReadRequest{State: state}, &read)
		values["calendar_zone"] = types.StringValue("UTC")
		if changed {
			values["starts_at"] = types.StringValue(start)
		}
		if read.Diagnostics.HasError() || !read.State.Raw.Equal(valueState(t, s, values).Raw) {
			t.Fatalf("drift read: %v %v", read.Diagnostics, read.State.Raw)
		}
	}
}

func TestWorkCalendarDeclarationWriteRequiresConfirmedConfiguration(t *testing.T) {
	for _, entry := range []bool{false, true} {
		t.Run(fmt.Sprint(entry), func(t *testing.T) {
			r := onpager.NewWorkCalendarResource()
			values := workCalendarValues()
			if entry {
				r = onpager.NewWorkCalendarEntryResource()
				values = workCalendarEntryValues()
			}
			s := configuredResource(t, r, func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("ETag", `"14"`)
				if entry {
					fmt.Fprintf(w, `{"id":%q,"calendar_id":%q,"revision":14,"aggregate_revision":100,"calendar_retired":false,"configuration":{"calendar_zone":"UTC","rule_type":"date","name":"Exception","effect":"working","start_date":"2027-05-01"}}`, fOtherTeam, fService)
				} else {
					fmt.Fprintf(w, `{"id":%q,"team_id":%q,"revision":14,"aggregate_revision":100,"retired":false,"configuration":%s}`, fService, fTeam, strings.Replace(calendarSettingsFixture, "Europe/Berlin", "UTC", 1))
				}
			})
			state := valueState(t, s, values)
			resp := resource.UpdateResponse{State: state}
			r.Update(t.Context(), resource.UpdateRequest{State: state, Plan: tfsdk.Plan{Schema: s, Raw: state.Raw}}, &resp)
			if !resp.Diagnostics.HasError() || resp.State.Raw.IsNull() {
				t.Fatal("unconfirmed write accepted or lost state")
			}
			var zone types.String
			var rev types.Int64
			resp.State.GetAttribute(t.Context(), path.Root("calendar_zone"), &zone)
			resp.State.GetAttribute(t.Context(), path.Root("revision"), &rev)
			if zone.ValueString() != "Europe/Berlin" || rev.ValueInt64() != 14 {
				t.Fatalf("lost committed write intent or revision: %s %s", zone, rev)
			}
		})
	}
}
