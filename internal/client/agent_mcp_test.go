package client_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/onpager/terraform-provider-onpager/internal/client"
)

const mcpServerItem = `{"id":"` + teamID + `","revision":7,"name":"obs","url":"https://obs.invalid/mcp","enabled":false,"has_token":true,"tools":[{"name":"logs","description":"Search logs","fixed":{"index":9007199254740993}}]}`

func TestAgentMCPServerRead(t *testing.T) {
	for name, item := range map[string]string{
		"disabled":             mcpServerItem,
		"empty":                "",
		"missing flag":         strings.Replace(mcpServerItem, `"enabled":false,`, "", 1),
		"missing token status": strings.Replace(mcpServerItem, `"has_token":true,`, "", 1),
		"invalid revision":     strings.Replace(mcpServerItem, `"revision":7`, `"revision":0`, 1),
		"invalid tool":         strings.Replace(mcpServerItem, `"Search logs"`, `"  "`, 1),
		"invalid fixed":        strings.Replace(mcpServerItem, `{"index":9007199254740993}`, `[]`, 1),
		"invalid URL":          strings.Replace(mcpServerItem, "obs.invalid", "secret@obs.invalid", 1),
		"missing tools":        strings.Replace(mcpServerItem, `"tools":`, `"other":`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/v1/agent/mcp-servers" || !strings.Contains(r.URL.Query().Get("filter"), teamID) {
					t.Error("read must use the exact MCP server UUID filter")
				}
				fmt.Fprintf(w, `{"items":[%s],"has_more":false}`, item)
			})
			v, found, err := c.GetAgentMCPServer(t.Context(), teamID)
			switch name {
			case "disabled":
				if err != nil || !found || v.ID != teamID || v.Revision != 7 || v.Enabled || !v.HasToken || len(v.Tools) != 1 || string(v.Tools[0].Fixed) != `{"index":9007199254740993}` {
					t.Fatal("incomplete or lossy server read", err)
				}
			case "empty":
				if err != nil || found {
					t.Fatal("complete empty page must mean absence")
				}
			default:
				if err == nil || strings.Contains(err.Error(), "secret") {
					t.Fatal("malformed MCP record accepted or disclosed")
				}
			}
		})
	}
}

func TestAgentMCPServerPut(t *testing.T) {
	for _, token := range []*string{nil, new(""), new("fixture-value")} {
		calls := 0
		c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			if r.Method != "PUT" || r.URL.RequestURI() != "/v1/agent/mcp-servers/"+teamID || r.Header.Get("If-Match") != "" {
				t.Error("must PUT the addressed UUID without If-Match")
			}
			var in map[string]json.RawMessage
			if json.NewDecoder(r.Body).Decode(&in) != nil || string(in["revision"]) != "7" || string(in["enabled"]) != "false" || string(in["tools"]) != "[]" || string(in["name"]) != `"obs"` {
				t.Error("missing fields in complete write")
			}
			value, set := in["token"]
			if set != (token != nil) || set && string(value) != fmt.Sprintf("%q", *token) {
				t.Error("token omission, clear and replacement must stay distinct")
			}
			fmt.Fprint(w, `{"revision":8}`)
		})
		in := client.AgentMCPServerWrite{Name: "obs", URL: "https://obs.invalid/mcp", Revision: 7, Tools: []client.AgentMCPTool{}, Token: token}
		v, err := c.PutAgentMCPServer(t.Context(), teamID, in)
		if err != nil || !v.Committed || v.Revision != 8 || calls != 1 || strings.Contains(fmt.Sprintf("%+v %#v", in, in), "fixture-value") {
			t.Fatal("unexpected write/receipt or disclosed credential", err)
		}
	}
}

func TestAgentMCPServerWriteError(t *testing.T) {
	for _, status := range []int{200, 201, 204, 403, 409, 500} {
		calls := 0
		c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.WriteHeader(status)
			fmt.Fprint(w, `{"revision":7,"error":{"code":"conflict","message":"fixture-value"}}`)
		})
		v, err := c.PutAgentMCPServer(t.Context(), teamID, client.AgentMCPServerWrite{
			Name: "obs", URL: "https://obs.invalid/mcp", Revision: 7, Tools: []client.AgentMCPTool{}, Token: new("fixture-value"),
		})
		if err == nil || strings.Contains(err.Error(), "fixture-value") || calls != 1 || v.Committed != (status < 300) || v.Revision != 0 {
			t.Fatal("bad receipt, error sanitization or retry")
		}
	}
}

func TestAgentMCPServerInvalidWritesAreLocal(t *testing.T) {
	c := fixtureClient(t, func(http.ResponseWriter, *http.Request) { t.Error("invalid input reached Control") })
	for name, modify := range map[string]func(*client.AgentMCPServerWrite){
		"name":           func(v *client.AgentMCPServerWrite) { v.Name = "A" },
		"URL":            func(v *client.AgentMCPServerWrite) { v.URL = "https://obs.invalid/mcp?token=fixture-value" },
		"token":          func(v *client.AgentMCPServerWrite) { v.Token = new("fixture-value\n") },
		"revision":       func(v *client.AgentMCPServerWrite) { v.Revision = -1 },
		"null tools":     func(v *client.AgentMCPServerWrite) { v.Tools = nil },
		"duplicate tool": func(v *client.AgentMCPServerWrite) { v.Tools = append(v.Tools, v.Tools[0]) },
		"tool name":      func(v *client.AgentMCPServerWrite) { v.Tools[0].Name = "logs/a" },
		"description":    func(v *client.AgentMCPServerWrite) { v.Tools[0].Description = strings.Repeat("ё", 513) },
		"fixed":          func(v *client.AgentMCPServerWrite) { v.Tools[0].Fixed = json.RawMessage(`{"a":1,"a":2}`) },
	} {
		t.Run(name, func(t *testing.T) {
			in := client.AgentMCPServerWrite{Name: "obs", URL: "https://obs.invalid/mcp", Tools: []client.AgentMCPTool{{Name: "logs", Description: "Search logs"}}}
			modify(&in)
			if _, err := c.PutAgentMCPServer(t.Context(), teamID, in); err == nil || strings.Contains(err.Error(), "fixture-value") {
				t.Fatal("invalid configuration accepted or disclosed")
			}
		})
	}
}

func TestAgentMCPServerRejectsLossyArgumentsBeforeWrite(t *testing.T) {
	for name, tc := range map[string]struct {
		value string
		lossy bool
	}{
		"large source id":  {`{"source_id":9007199254740993}`, true},
		"nested array":     {`{"filters":[1,{"selection":[-9007199254740993]}]}`, true},
		"precise fraction": {`{"n":0.10000000000000001}`, true},
		"overflow":         {`{"n":1e999999999}`, true},
		"underflow":        {`{"n":1e-999999999}`, true},
		"safe exponents":   {`{"n":[1.0,1e1,0.1,9007199254740992,"9007199254740993"]}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			c := fixtureClient(t, func(w http.ResponseWriter, q *http.Request) {
				calls++
				var in struct {
					Tools []client.AgentMCPTool `json:"tools"`
				}
				if json.NewDecoder(q.Body).Decode(&in) != nil || len(in.Tools) != 1 || string(in.Tools[0].Fixed) != tc.value {
					t.Error("changed fixed arguments on the wire")
				}
				fmt.Fprint(w, `{"revision":1}`)
			})
			in := client.AgentMCPServerWrite{Name: "obs", URL: "https://obs.invalid/mcp", Tools: []client.AgentMCPTool{{Name: "logs", Description: "Search logs", Fixed: json.RawMessage(tc.value)}}}
			_, err := c.PutAgentMCPServer(t.Context(), teamID, in)
			if tc.lossy && (err == nil || calls != 0 || !strings.Contains(err.Error(), "fixed_json")) {
				t.Fatal("lossy number must be rejected before PUT")
			}
			if !tc.lossy && (err != nil || calls != 1) {
				t.Fatal("safe numeric representation rejected", err)
			}
		})
	}
}
