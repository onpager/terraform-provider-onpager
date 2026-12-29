package client_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/onpager/terraform-provider-onpager/internal/client"
)

const (
	correlationBase   = "/v1/correlation-rules"
	correlationGlobal = `"name":"By host","all_integrations":true,"integration_ids":[],"expression":"true","fields":[" zone/name ","db.id"],"include_service":false,"window_minutes":15,"enabled":false,"grouping_enabled":false,"grouping_max_minutes":0,"grouping_priority":0`
	correlationTeam   = `"name":"By service","team_id":"` + serviceID + `","all_integrations":false,"integration_ids":["` + teamID + `"],"expression":"false","fields":[],"include_service":true,"window_minutes":15,"enabled":true,"grouping_enabled":true,"grouping_max_minutes":60,"grouping_priority":42`
)

func correlationInput() client.CorrelationRuleInput {
	return client.CorrelationRuleInput{Name: "By host", AllIntegrations: true, IntegrationIDs: []string{}, Expression: "true", Fields: []string{" zone/name ", "db.id"}, WindowMinutes: 15}
}

func correlationBody(fields string, revision int64) string {
	return fmt.Sprintf(`{"id":%q,"revision":%d,"created_at":"2026-12-25T00:00:00Z","updated_at":"2026-12-25T00:00:00Z",%s}`, teamID, revision, fields)
}

// Scope changes, including clearing a team, replace the whole declaration.
// The API returns the complete rule even for a no-op PATCH.
func TestCorrelationRuleFullReplacement(t *testing.T) {
	const item = correlationBase + "/" + teamID
	steps := []struct {
		method, path, match, fields string
		revision                    int64
	}{
		{"POST", correlationBase, "", correlationGlobal, 1},
		{"GET", item, "", correlationGlobal, 1},
		{"PATCH", item, `"1"`, correlationGlobal, 1},
		{"PATCH", item, `"1"`, correlationTeam, 2},
		{"PATCH", item, `"2"`, correlationGlobal, 3},
		{"DELETE", item, `"3"`, "", 0},
	}
	calls := 0
	c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		if calls >= len(steps) {
			t.Error("unexpected request")
			w.WriteHeader(500)
			return
		}
		step := steps[calls]
		calls++
		if r.Method != step.method || r.URL.RequestURI() != step.path || r.Header.Get("If-Match") != step.match {
			t.Errorf("step %d: unexpected %s %s If-Match=%q", calls, r.Method, r.URL, r.Header.Get("If-Match"))
		}
		body, _ := io.ReadAll(r.Body)
		if r.Method == "POST" || r.Method == "PATCH" {
			var want, got map[string]any
			if json.Unmarshal([]byte("{"+step.fields+"}"), &want) != nil || json.Unmarshal(body, &got) != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("step %d incomplete or reordered body: %s", calls, body)
			}
		} else if len(body) > 0 {
			t.Errorf("unexpected %s body", r.Method)
		}
		if step.method == "DELETE" {
			w.WriteHeader(204)
			return
		}
		w.Header().Set("ETag", fmt.Sprintf(`"%d"`, step.revision))
		if step.method == "POST" {
			w.WriteHeader(201)
		}
		io.WriteString(w, correlationBody(step.fields, step.revision))
	})
	ctx := t.Context()
	global := correlationInput()
	v, err := c.CreateCorrelationRule(ctx, global)
	if err != nil || v.ID != teamID || v.Revision != 1 || !v.Committed || v.Enabled {
		t.Fatalf("create: %+v %v", v, err)
	}
	v, err = c.GetCorrelationRule(ctx, teamID)
	if err != nil || v.Committed || !reflect.DeepEqual(v.CorrelationRuleInput, global) {
		t.Fatalf("disabled read: %+v %v", v, err)
	}
	v, err = c.UpdateCorrelationRule(ctx, teamID, 1, global)
	if err != nil || !v.Committed || v.Revision != 1 {
		t.Fatalf("no-op: %+v %v", v, err)
	}
	team := serviceID
	scoped := client.CorrelationRuleInput{Name: "By service", TeamID: &team, IntegrationIDs: []string{teamID}, Expression: "false", Fields: []string{}, IncludeService: true, WindowMinutes: 15, Enabled: true, GroupingEnabled: true, GroupingMaxMinutes: 60, GroupingPriority: 42}
	v, err = c.UpdateCorrelationRule(ctx, teamID, 1, scoped)
	if err != nil || !reflect.DeepEqual(v.CorrelationRuleInput, scoped) || v.Revision != 2 {
		t.Fatalf("team: %+v %v", v, err)
	}
	v, err = c.UpdateCorrelationRule(ctx, teamID, 2, global)
	if err != nil || v.TeamID != nil || v.Revision != 3 {
		t.Fatalf("global: %+v %v", v, err)
	}
	if err = c.DeleteCorrelationRule(ctx, teamID, 3); err != nil || calls != len(steps) {
		t.Fatalf("delete: %v, calls=%d", err, calls)
	}
}

func TestCorrelationRuleRejectsUntrustedResponses(t *testing.T) {
	body := correlationBody(correlationGlobal, 7)
	for _, tt := range []struct{ name, tag, body string }{
		{"missing etag", "", body}, {"weak etag", `W/"7"`, body}, {"different etag", `"8"`, body},
		{"wrong identity", `"7"`, strings.Replace(body, teamID, serviceID, 1)},
		{"missing enabled", `"7"`, strings.Replace(body, `"enabled":false,`, "", 1)},
		{"missing cap", `"7"`, strings.Replace(body, `"grouping_max_minutes":0,`, "", 1)},
		{"null list", `"7"`, strings.Replace(body, "[]", "null", 1)},
		{"null team", `"7"`, strings.Replace(body, `"name":`, `"team_id":null,"name":`, 1)},
		{"bad limit", `"7"`, strings.Replace(body, `"grouping_max_minutes":0`, `"grouping_max_minutes":60`, 1)},
		{"duplicate revision", `"7"`, strings.Replace(body, `"revision":`, `"revision":5,"revision":`, 1)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := fixtureClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("ETag", tt.tag)
				io.WriteString(w, tt.body)
			})
			if _, err := c.GetCorrelationRule(t.Context(), teamID); err == nil {
				t.Fatal("untrusted response accepted")
			}
		})
	}
}

func TestCorrelationRuleFailsClosed(t *testing.T) {
	calls := 0
	c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(409)
		io.WriteString(w, `{"error":{"code":"conflict","message":"secret!"}}`)
	})
	_, err := c.CreateCorrelationRule(t.Context(), correlationInput())
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 409 || strings.Contains(err.Error(), "secret!") {
		t.Fatalf("unsafe error: %v", err)
	}
	if _, err = c.GetCorrelationRule(t.Context(), "../preview"); err == nil {
		t.Error("bad UUID allowed")
	}
	if _, err = c.UpdateCorrelationRule(t.Context(), teamID, 0, correlationInput()); err == nil {
		t.Error("unconditional PATCH allowed")
	}
	if err = c.DeleteCorrelationRule(t.Context(), teamID, -1); err == nil {
		t.Error("unconditional DELETE allowed")
	}
	if calls != 1 {
		t.Errorf("%d requests, want just the conflicted create", calls)
	}
}

func TestCorrelationRuleBounds(t *testing.T) {
	team := serviceID
	for _, tc := range []struct {
		name   string
		modify func(*client.CorrelationRuleInput)
	}{
		{"blank name", func(v *client.CorrelationRuleInput) { v.Name = "\t" }},
		{"long name", func(v *client.CorrelationRuleInput) { v.Name = strings.Repeat("я", 201) }},
		{"NUL", func(v *client.CorrelationRuleInput) { v.Expression = "x\x00" }},
		{"long expression", func(v *client.CorrelationRuleInput) { v.Expression = strings.Repeat("я", 2049) }},
		{"null integrations", func(v *client.CorrelationRuleInput) { v.IntegrationIDs = nil }},
		{"unexpected integration", func(v *client.CorrelationRuleInput) { v.IntegrationIDs = []string{teamID} }},
		{"missing integrations", func(v *client.CorrelationRuleInput) { v.AllIntegrations = false }},
		{"invalid integration", func(v *client.CorrelationRuleInput) {
			v.AllIntegrations = false
			v.IntegrationIDs = []string{"invalid"}
		}},
		{"repeated integration", func(v *client.CorrelationRuleInput) {
			v.AllIntegrations = false
			v.IntegrationIDs = []string{teamID, teamID}
		}},
		{"invalid team", func(v *client.CorrelationRuleInput) { id := "00000000-0000-0000-0000-000000000000"; v.TeamID = &id }},
		{"global service", func(v *client.CorrelationRuleInput) { v.IncludeService = true }},
		{"null fields", func(v *client.CorrelationRuleInput) { v.IncludeService = true; v.TeamID = &team; v.Fields = nil }},
		{"missing fields", func(v *client.CorrelationRuleInput) { v.Fields = []string{} }},
		{"duplicate fields", func(v *client.CorrelationRuleInput) { v.Fields = []string{"a", "a"} }},
		{"blank field", func(v *client.CorrelationRuleInput) { v.Fields = []string{" "} }},
		{"long field", func(v *client.CorrelationRuleInput) { v.Fields = []string{strings.Repeat("я", 129)} }},
		{"too many fields", func(v *client.CorrelationRuleInput) {
			for i := range 15 {
				v.Fields = append(v.Fields, fmt.Sprint(i))
			}
		}},
		{"too many integrations", func(v *client.CorrelationRuleInput) {
			v.AllIntegrations = false
			for i := range 101 {
				v.IntegrationIDs = append(v.IntegrationIDs, fmt.Sprintf("%08d-2222-4222-8222-222222222222", i))
			}
		}},
		{"short window", func(v *client.CorrelationRuleInput) { v.WindowMinutes = 0 }},
		{"long window", func(v *client.CorrelationRuleInput) { v.WindowMinutes = 1441 }},
		{"short cap", func(v *client.CorrelationRuleInput) { v.GroupingEnabled = true; v.GroupingMaxMinutes = 14 }},
		{"long cap", func(v *client.CorrelationRuleInput) { v.GroupingEnabled = true; v.GroupingMaxMinutes = 1441 }},
		{"without grouping", func(v *client.CorrelationRuleInput) { v.GroupingMaxMinutes = 60 }},
		{"negative priority", func(v *client.CorrelationRuleInput) { v.GroupingPriority = -1 }},
		{"priority overflow", func(v *client.CorrelationRuleInput) { v.GroupingPriority = 2147483648 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := correlationInput()
			tc.modify(&in)
			if err := in.Validate(); err == nil {
				t.Error("accepted invalid declaration")
			}
		})
	}
	in := correlationInput()
	in.Name = strings.Repeat("я", 200)
	in.Expression = strings.Repeat("я", 2048)
	in.Fields = []string{strings.Repeat("я", 128)}
	in.GroupingEnabled = true
	in.GroupingPriority = 2147483647
	for _, cap := range []int64{0, 15, 1440} {
		in.GroupingMaxMinutes = cap
		if err := in.Validate(); err != nil {
			t.Errorf("valid cap %d: %v", cap, err)
		}
	}
}

func TestCorrelationRuleRejectsMalformedWrites(t *testing.T) {
	for _, tc := range []struct {
		name, tag, body string
		revision        int64
	}{
		{"older", `"6"`, correlationBody(correlationGlobal, 6), 0},
		{"different tag", `"7"`, correlationBody(correlationGlobal, 8), 0},
		{"foreign UUID", `"8"`, strings.Replace(correlationBody(correlationGlobal, 8), teamID, serviceID, 1), 0},
		{"wrong content", `"8"`, correlationBody(correlationTeam, 8), 8},
		{"missing content", `"8"`, `{"id":"` + teamID + `","revision":8}`, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := fixtureClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("ETag", tc.tag)
				io.WriteString(w, tc.body)
			})
			got, err := c.UpdateCorrelationRule(t.Context(), teamID, 7, correlationInput())
			if err == nil || !got.Committed || got.Revision != tc.revision || got.ID == serviceID {
				t.Fatalf("untrusted receipt: %+v %v", got, err)
			}
		})
	}
}
