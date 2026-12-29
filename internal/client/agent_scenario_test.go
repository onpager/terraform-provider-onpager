package client

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const scenarioUUID = "33333333-3333-4333-8333-333333333333"
const scenarioTeam = "11111111-1111-4111-8111-111111111111"
const scenarioProfile = "22222222-2222-4222-8222-222222222222"

func TestAgentScenarioPublicationProtectsEveryRevision(t *testing.T) {
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "PUT" || r.URL.Path != "/v1/agent/scenarios/"+scenarioUUID || r.Header.Get("If-Match") != "" || r.URL.RawQuery != "" {
			t.Error("unexpected scenario write")
		}
		var b map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&b)
		if len(b) != 8 || string(b["protect_overrides"]) != "true" || string(b["name"]) != `"db"` ||
			string(b["prompt"]) != `"Inspect."` || string(b["customizable"]) != "false" || string(b["chat_mode"]) != `"off"` ||
			string(b["revision"]) != fmt.Sprint(calls-1) {
			t.Error("unprotected or incomplete publication")
		}
		if calls == 3 {
			if string(b["profiles"]) != "[]" || string(b["enabled"]) != "false" {
				t.Error("disable omitted empty bindings or false")
			}
		} else if string(b["profiles"]) != `["`+scenarioProfile+`"]` || string(b["enabled"]) != "true" {
			t.Error("profile assignment missing")
		}
		fmt.Fprintf(w, `{"revision":%d}`, calls)
	}))
	defer s.Close()
	c, _ := New(s.URL, "token")
	in := AgentScenario{Name: "db", ChatMode: "off", Prompt: "Inspect.", Enabled: true, Profiles: []string{scenarioProfile}}
	for i := int64(0); i <= 2; i++ {
		in.Revision = i
		if i == 2 {
			in.Enabled, in.Profiles = false, []string{}
		}
		out, err := c.PutAgentScenario(t.Context(), scenarioUUID, in)
		if err != nil || !out.Committed || out.Revision != i+1 || calls != int(i+1) {
			t.Fatalf("receipt %+v, error %v, calls %d", out, err, calls)
		}
	}
}

func TestAgentScenarioReadOnlyTrustsCompleteViews(t *testing.T) {
	shared := `{"id":"` + scenarioUUID + `","name":"db","chat_mode":"off","revision":4,"enabled":false,"customizable":true,"prompt":"Inspect.","profiles":[]}`
	team := `{"id":"` + scenarioUUID + `","revision":4,"customizable":true,"profile_enabled":true,"override_revision":2,"prompt":"Inspect.","inherited":false}`
	inherited := strings.Replace(team, `"prompt":"Inspect.","inherited":false`, `"inherited":true`, 1)
	for _, tc := range []struct {
		name, item  string
		team, valid bool
	}{
		{"disabled", shared, false, true},
		{"no enabled", strings.Replace(shared, `"enabled":false,`, "", 1), false, false},
		{"null profiles", strings.Replace(shared, "[]", "null", 1), false, false},
		{"unassigned", strings.Replace(shared, `"enabled":false`, `"enabled":true`, 1), false, false},
		{"unknown mode", strings.Replace(shared, "off", "yes", 1), false, false},
		{"invalid profile id", strings.Replace(shared, "[]", `["bad"]`, 1), false, false},
		{"duplicate profile", strings.Replace(shared, "[]", `["`+scenarioProfile+`","`+scenarioProfile+`"]`, 1), false, false},
		{"team override", team, true, true},
		{"team inherited", inherited, true, true},
		{"disabled profile", strings.Replace(team, `"profile_enabled":true`, `"profile_enabled":false`, 1), true, true},
		{"wrong ID", strings.Replace(team, scenarioUUID, scenarioProfile, 1), true, false},
		{"duplicate key", strings.Replace(team, `"revision":4`, `"revision":3,"revision":4`, 1), true, false},
		{"missing profile flag", strings.Replace(team, `"profile_enabled":true,`, "", 1), true, false},
		{"inherited with text", strings.Replace(team, "false", "true", 1), true, false},
		{"inherited with null prompt", strings.Replace(inherited, `"inherited":true`, `"inherited":true,"prompt":null`, 1), true, false},
		{"no inheritance flag", strings.Replace(team, `,"inherited":false`, "", 1), true, false},
		{"no override revision", strings.Replace(team, `"override_revision":2,`, "", 1), true, false},
		{"no override revision yet", strings.Replace(team, `"override_revision":2`, `"override_revision":0`, 1), true, false},
		{"hidden prompt", strings.Replace(team, "Inspect.", "", 1), true, false},
		{"missing option", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				route := "/v1/agent/scenarios"
				if tc.team {
					route = "/v1/teams/" + scenarioTeam + "/agent/scenarios/" + scenarioUUID
					if r.Method != "GET" || r.URL.Path != route || r.URL.RawQuery != "" {
						t.Error("expected direct team instruction read")
					}
					fmt.Fprint(w, tc.item)
					return
				}
				if r.Method != "GET" || r.URL.Path != route || !strings.Contains(r.URL.Query().Get("filter"), scenarioUUID) {
					t.Error("expected exact scenario read")
				}
				fmt.Fprintf(w, `{"items":[%s],"has_more":false}`, tc.item)
			}))
			defer s.Close()
			c, _ := New(s.URL, "token")
			var err error
			if tc.team {
				var out TeamAgentScenario
				out, err = c.GetTeamAgentScenario(t.Context(), scenarioTeam, scenarioUUID)
				if err == nil && (out.Revision != 4 || out.OverrideRevision != 2 || !out.Customizable || out.Inherited != (tc.name == "team inherited") || out.Inherited != (out.Prompt == "") || out.ProfileEnabled != (tc.name != "disabled profile")) {
					t.Error("incorrect team revisions or inheritance")
				}
			} else {
				var out AgentScenario
				var found bool
				out, found, err = c.GetAgentScenario(t.Context(), scenarioUUID)
				if err == nil && (!found || out.Enabled || out.Profiles == nil || out.Revision != 4 || !out.Customizable || out.Prompt != "Inspect.") {
					t.Error("lost disabled scenario")
				}
			}
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v, error=%v", tc.valid, err)
			}
		})
	}
}

func TestAgentScenarioTeamReceiptsUseOverrideRevision(t *testing.T) {
	for _, tc := range []struct {
		status  int
		receipt string
		valid   bool
	}{
		{200, `{"revision":3}`, true},
		{200, `{"revision":8}`, false},
		{200, `{}`, false},
		{200, `{`, false},
		{403, `{"error":{"code":"forbidden","message":"private"}}`, false},
		{409, `{"error":{"code":"conflict","message":"private"}}`, false},
	} {
		t.Run(fmt.Sprint(tc.status, tc.receipt), func(t *testing.T) {
			calls := 0
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				var b map[string]json.RawMessage
				_ = json.NewDecoder(r.Body).Decode(&b)
				if r.Method != "PUT" || r.URL.Path != "/v1/teams/"+scenarioTeam+"/agent/scenarios/"+scenarioUUID || r.Header.Get("If-Match") != "" ||
					len(b) != 3 || string(b["revision"]) != "7" || string(b["override_revision"]) != "2" || string(b["prompt"]) != `""` {
					t.Error("reset lost precondition, scope or empty prompt")
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.receipt)
			}))
			defer s.Close()
			c, _ := New(s.URL, "token")
			out, err := c.PutTeamAgentScenario(t.Context(), scenarioTeam, scenarioUUID, 7, 2, "")
			if (err == nil) != tc.valid || out.Committed != (tc.status == 200) || calls != 1 || strings.Contains(fmt.Sprint(err), "private") || (out.Revision == 3) != tc.valid || (!tc.valid && out.Revision != 0) {
				t.Fatalf("receipt %+v, error %v, calls %d", out, err, calls)
			}
		})
	}
}

func TestAgentScenarioFormattingKeepsPromptsPrivate(t *testing.T) {
	for _, scenario := range []any{AgentScenario{Prompt: "private-instructions"}, TeamAgentScenario{Prompt: "private-instructions"}} {
		if strings.Contains(fmt.Sprintf("%+v %#v", scenario, scenario), "private-instructions") {
			t.Error("scenario formatting disclosed a sensitive prompt")
		}
	}
}
