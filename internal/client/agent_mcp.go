package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
)

const agentMCPServers = "/v1/agent/mcp-servers"

var (
	agentMCPName     = regexp.MustCompile(`^[a-z][a-z0-9_]{0,15}$`)
	agentMCPToolName = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,128}$`)
)

type AgentMCPTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Fixed       json.RawMessage `json:"fixed,omitempty"`
}

type AgentMCPServer struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	URL      string         `json:"url"`
	Revision int64          `json:"revision"`
	Enabled  bool           `json:"enabled"`
	HasToken bool           `json:"has_token"`
	Tools    []AgentMCPTool `json:"tools"`
}

type AgentMCPServerWrite struct {
	Name     string         `json:"name"`
	URL      string         `json:"url"`
	Revision int64          `json:"revision"`
	Enabled  bool           `json:"enabled"`
	Token    *string        `json:"token,omitempty"`
	Tools    []AgentMCPTool `json:"tools"`
}

func (AgentMCPServerWrite) String() string   { return "[REDACTED]" }
func (AgentMCPServerWrite) GoString() string { return "[REDACTED]" }

func validAgentToken(value string) bool {
	return len(value) <= 4096 && !strings.ContainsFunc(value, func(r rune) bool { return r < 33 || r > 126 })
}

// Keep fixed arguments as raw JSON on both reads and full replacements.
// Decoding them through float64 would alter integer IDs and decimal values.
func (v AgentMCPServerWrite) Validate() error {
	if !agentMCPName.MatchString(v.Name) {
		return errors.New("MCP server name must match ^[a-z][a-z0-9_]{0,15}$")
	}
	if _, err := NormalizeProviderBaseURL(v.URL); err != nil || v.URL == "" {
		return errors.New("MCP server url must be an absolute HTTP(S) URL with a clean path and no credentials, query or fragment")
	}
	if v.Revision < 0 || v.Revision >= 1<<62 {
		return errors.New("invalid MCP server revision")
	}
	if v.Token != nil && !validAgentToken(*v.Token) {
		return errors.New("MCP token must contain at most 4096 printable ASCII characters without spaces")
	}
	if v.Tools == nil {
		return errors.New("supply the complete MCP tools list, using [] for no tools")
	}
	seen := make(map[string]bool, len(v.Tools))
	for _, tool := range v.Tools {
		if !agentMCPToolName.MatchString(tool.Name) || seen[tool.Name] {
			return errors.New("MCP tool names must be distinct and match ^[a-zA-Z0-9_.-]{1,128}$")
		}
		seen[tool.Name] = true
		if strings.TrimSpace(tool.Description) == "" || len(tool.Description) > 1024 {
			return errors.New("each MCP tool requires a nonblank description of at most 1024 bytes")
		}
		if tool.Fixed != nil && !ValidAgentJSONObject(string(tool.Fixed)) {
			return errors.New("MCP tool fixed_json must encode a JSON object without duplicate keys")
		}
	}
	return nil
}

func (c *Client) GetAgentMCPServer(ctx context.Context, id string) (AgentMCPServer, bool, error) {
	data, found, err := agentItem(ctx, c, agentMCPServers, id)
	if err != nil || !found {
		return AgentMCPServer{}, false, err
	}
	var row struct {
		AgentMCPServer
		Enabled  *bool `json:"enabled"`
		HasToken *bool `json:"has_token"`
	}
	if json.Unmarshal(data, &row) != nil || row.Enabled == nil || row.HasToken == nil || row.Revision <= 0 {
		return AgentMCPServer{}, false, errors.New("OnPager returned incomplete MCP server metadata")
	}
	out := row.AgentMCPServer
	out.Enabled, out.HasToken = *row.Enabled, *row.HasToken
	if err := (AgentMCPServerWrite{Name: out.Name, URL: out.URL, Revision: out.Revision, Tools: out.Tools}).Validate(); err != nil {
		return AgentMCPServer{}, false, err
	}
	return out, true, nil
}

func (c *Client) PutAgentMCPServer(ctx context.Context, id string, in AgentMCPServerWrite) (AgentRevisionReceipt, error) {
	if !validResponseID(id) {
		return AgentRevisionReceipt{}, errors.New("invalid MCP server UUID")
	}
	if err := in.Validate(); err != nil {
		return AgentRevisionReceipt{}, err
	}
	return c.agentRevisionWrite(ctx, http.MethodPut, agentMCPServers+"/"+id, in, in.Revision)
}
