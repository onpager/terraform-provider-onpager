package client_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/onpager/terraform-provider-onpager/internal/client"
)

const profileSource = `{"model":"office/fast","default_agent":"oncall","agents":{"oncall":{"system":"{{ .Scenario }}"}},"providers":{"office":{"package":"@opencode/ai/providers/openai-compatible","env":["LLM_KEY"],"settings":{"baseURL":"https://model.example.invalid/v1"},"body":{"large":9007199254740993}}}}`

func profileWrite() client.AgentProfileInput {
	return client.AgentProfileInput{
		AgentProfileSettings: client.AgentProfileSettings{
			ID: serviceID, TeamID: new(teamID), Revision: 7, Grants: map[string][]string{"obs": {"logs"}},
			MaxTokens: 50000, MaxTools: -1, TimeoutSeconds: 100,
		},
		OpenCode: json.RawMessage(profileSource), Secrets: map[string]string{"LLM_KEY": "fixture-secret"},
	}
}

func profileInfo(rev int) string {
	return fmt.Sprintf(`{"id":%q,"team_id":%q,"revision":%d,"enabled":true,"model":"fast","tools":["obs.logs"]}`, serviceID, teamID, rev)
}

func profileDocument() string {
	return fmt.Sprintf(`{"id":%q,"team_id":%q,"revision":8,"document":%q,"grants":{"obs":["logs"]},"max_tokens":50000,"max_tools":-1,"timeout_seconds":100}`, serviceID, teamID, profileSource)
}

func TestAgentProfileLocalValidationSaveReadDisable(t *testing.T) {
	calls := 0
	var validated string
	c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("If-Match") != "" || r.URL.RawQuery != "" {
			t.Error("must use the body revision without provider checks")
		}
		body, _ := io.ReadAll(r.Body)
		switch calls {
		case 1:
			if r.Method != "POST" || r.URL.Path != "/v1/agent/profiles/validate" {
				t.Error("expected local preflight")
			}
			var in map[string]json.RawMessage
			if json.Unmarshal(body, &in) != nil || len(in) != 9 || string(in["revision"]) != "7" || string(in["id"]) != fmt.Sprintf("%q", serviceID) ||
				string(in["team_id"]) != fmt.Sprintf("%q", teamID) || string(in["grants"]) != `{"obs":["logs"]}` || string(in["secrets"]) != `{"LLM_KEY":"fixture-secret"}` ||
				string(in["opencode"]) != profileSource || string(in["max_tokens"]) != "50000" || string(in["max_tools"]) != "-1" || string(in["timeout_seconds"]) != "100" {
				t.Error("expected full profile and exact OpenCode numeric values")
			}
			validated = string(body)
			fmt.Fprint(w, profileInfo(7))
		case 2:
			if r.Method != "POST" || r.URL.Path != "/v1/agent/profiles" || string(body) != validated {
				t.Error("save must send the validated body unchanged")
			}
			fmt.Fprint(w, profileInfo(8))
		case 3:
			if r.Method != "GET" || r.URL.Path != "/v1/agent/profiles/"+serviceID || len(body) != 0 {
				t.Error("expected direct document read")
			}
			fmt.Fprint(w, profileDocument())
		case 4:
			if r.Method != "POST" || r.URL.Path != "/v1/agent/profiles/"+serviceID+"/disable" || string(body) != `{"revision":8}` {
				t.Error("must disable with the saved revision only")
			}
			fmt.Fprint(w, `{"revision":9}`)
		default:
			t.Error("unexpected discovery, trial, retry or other request")
		}
	})
	v, err := c.SaveAgentProfile(t.Context(), profileWrite())
	if err != nil || !v.Committed || v.Revision != 8 {
		t.Fatal("save", err)
	}
	doc, err := c.GetAgentProfile(t.Context(), serviceID)
	if err != nil || doc.Document != profileSource || doc.Revision != 8 || doc.TeamID == nil || *doc.TeamID != teamID || len(doc.Grants["obs"]) != 1 {
		t.Fatal("read", err)
	}
	if err := c.DisableAgentProfile(t.Context(), serviceID, 8); err != nil || calls != 4 {
		t.Fatal("disable", err)
	}
}

func TestAgentProfileRejectsInvalidOrStaleReceipts(t *testing.T) {
	for _, tc := range []struct {
		name         string
		step, status int
		body         string
		committed    bool
	}{
		{"forbidden", 1, 403, `{"error":{"code":"forbidden","message":"fixture-secret"}}`, false},
		{"wrong validation scope", 1, 200, strings.Replace(profileInfo(7), teamID, serviceID, 1), false},
		{"wrong validation model", 1, 200, strings.Replace(profileInfo(7), "fast", "other", 1), false},
		{"wrong saved model", 2, 200, strings.Replace(profileInfo(8), "fast", "other", 1), true},
		{"wrong validation revision", 1, 200, profileInfo(8), false},
		{"stale save", 2, 409, `{"error":{"code":"conflict","message":"fixture-secret"}}`, false},
		{"malformed save", 2, 200, `{"fixture-secret":null}`, true},
		{"foreign save", 2, 200, strings.Replace(profileInfo(8), serviceID, teamID, 1), true},
		{"wrong save revision", 2, 200, profileInfo(10), true},
		{"missing tool", 2, 200, strings.Replace(profileInfo(8), `"obs.logs"`, "", 1), true},
		{"disabled", 2, 200, strings.Replace(profileInfo(8), "true", "false", 1), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				if calls < tc.step {
					fmt.Fprint(w, profileInfo(7))
					return
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			v, err := c.SaveAgentProfile(t.Context(), profileWrite())
			if calls != tc.step || err == nil || strings.Contains(err.Error(), "fixture-secret") || v.Committed != tc.committed || v.Revision != 0 {
				t.Fatal("invalid confirmation accepted, replayed or exposed")
			}
		})
	}
}

func TestAgentProfileRejectsIncompleteDocuments(t *testing.T) {
	for name, invalid := range map[string]string{
		"wrong UUID":        strings.Replace(profileDocument(), serviceID, teamID, 1),
		"invalid team":      strings.Replace(profileDocument(), teamID, "invalid", 1),
		"missing budget":    strings.Replace(profileDocument(), `,"max_tools":-1`, "", 1),
		"unusable revision": strings.Replace(profileDocument(), `"revision":8`, `"revision":0`, 1),
		"duplicate tools":   strings.Replace(profileDocument(), `["logs"]`, `["logs","logs"]`, 1),
		"invalid JSON":      strings.Replace(profileDocument(), fmt.Sprintf("%q", profileSource), `"[]"`, 1),
		"duplicate key":     strings.Replace(profileDocument(), fmt.Sprintf("%q", profileSource), `"{\"model\":1,\"model\":2}"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			c := fixtureClient(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, invalid) })
			if _, err := c.GetAgentProfile(t.Context(), serviceID); err == nil {
				t.Fatal("malformed profile accepted")
			}
		})
	}
}

func TestAgentProfileDisableFailsClosed(t *testing.T) {
	for _, status := range []int{200, 204, 403, 409, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			calls := 0
			c := fixtureClient(t, func(w http.ResponseWriter, _ *http.Request) {
				calls++
				w.WriteHeader(status)
				fmt.Fprint(w, `{"revision":7}`)
			})
			if c.DisableAgentProfile(t.Context(), serviceID, 0) == nil || calls != 0 {
				t.Fatal("unconditional disable")
			}
			if c.DisableAgentProfile(t.Context(), serviceID, 7) == nil || calls != 1 {
				t.Fatal("unconfirmed disable or retry")
			}
		})
	}
}

func TestAgentProfileRejectsInvalidWritesLocally(t *testing.T) {
	c := fixtureClient(t, func(http.ResponseWriter, *http.Request) { t.Error("invalid profile reached Control") })
	for name, modify := range map[string]func(*client.AgentProfileInput){
		"id":              func(v *client.AgentProfileInput) { v.ID = "invalid" },
		"scope":           func(v *client.AgentProfileInput) { v.TeamID = new("") },
		"revision":        func(v *client.AgentProfileInput) { v.Revision = -1 },
		"budget":          func(v *client.AgentProfileInput) { v.MaxTokens = 255 },
		"tools":           func(v *client.AgentProfileInput) { v.MaxTools = -2 },
		"timeout":         func(v *client.AgentProfileInput) { v.TimeoutSeconds = 121 },
		"empty selection": func(v *client.AgentProfileInput) { v.Grants["obs"] = nil },
		"wrong server":    func(v *client.AgentProfileInput) { v.Grants["OBS"] = []string{"logs"} },
		"invalid tool":    func(v *client.AgentProfileInput) { v.Grants["obs"] = []string{"bad tool"} },
		"duplicate key": func(v *client.AgentProfileInput) {
			v.OpenCode = json.RawMessage(`{"model":"other","model":"office/fast"}`)
		},
		"invalid token":      func(v *client.AgentProfileInput) { v.Secrets["LLM_KEY"] = "fixture-secret\n" },
		"unreferenced token": func(v *client.AgentProfileInput) { v.Secrets["OTHER"] = "fixture-secret" },
		"oversize envelope": func(v *client.AgentProfileInput) {
			v.OpenCode = json.RawMessage(strings.Replace(profileSource, ".Scenario", strings.Repeat("x", 1<<20), 1))
		},
	} {
		t.Run(name, func(t *testing.T) {
			in := profileWrite()
			modify(&in)
			if strings.Contains(fmt.Sprintf("%+v %#v", in, in), "fixture-secret") {
				t.Fatal("write formats raw secrets")
			}
			if _, err := c.SaveAgentProfile(t.Context(), in); err == nil || strings.Contains(err.Error(), "fixture-secret") {
				t.Fatal("invalid input accepted or exposed")
			}
		})
	}
}

func TestAgentProfileConfirmsSelectedModelOverride(t *testing.T) {
	in := profileWrite()
	in.OpenCode = json.RawMessage(strings.Replace(profileSource, `"env":`, `"models":{"fast":{"modelID":"internal/model-07"}},"env":`, 1))
	for _, model := range []string{"fast", "internal/model-07"} {
		t.Run(model, func(t *testing.T) {
			calls := 0
			c := fixtureClient(t, func(w http.ResponseWriter, _ *http.Request) {
				calls++
				fmt.Fprint(w, strings.Replace(profileInfo(6+calls), "fast", model, 1))
			})
			result, err := c.SaveAgentProfile(t.Context(), in)
			if model == "fast" {
				if calls != 1 || err == nil || result.Committed {
					t.Fatal("a response naming the alias instead of the selected model must stop publication")
				}
			} else if calls != 2 || err != nil || !result.Committed || result.Revision != 8 {
				t.Fatal("modelID override was not honored")
			}
		})
	}
}

func TestAgentProfileReferenceDestinations(t *testing.T) {
	refs, err := client.AgentProfileReferences(strings.Replace(profileSource, "https://model.example.invalid/v1", "https://MODEL.example.invalid:443/v1/", 1))
	if err != nil || refs["LLM_KEY"] != "https://model.example.invalid/v1" {
		t.Fatal("binding must compare canonical provider destinations")
	}
	_, err = client.AgentProfileReferences(strings.Replace(profileSource, "https://model.example.invalid/v1", "https://secret@model.example.invalid/v1", 1))
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal("embedded URL credential accepted or disclosed")
	}
}
