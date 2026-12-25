package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

const agentProfilesPath = "/v1/agent/profiles"

type AgentProfileSettings struct {
	ID             string              `json:"id"`
	TeamID         *string             `json:"team_id,omitempty"`
	Revision       int64               `json:"revision"`
	Grants         map[string][]string `json:"grants,omitempty"`
	MaxTokens      int64               `json:"max_tokens"`
	MaxTools       int64               `json:"max_tools"`
	TimeoutSeconds int64               `json:"timeout_seconds"`
}

type AgentProfileInput struct {
	AgentProfileSettings
	OpenCode json.RawMessage   `json:"opencode"`
	Secrets  map[string]string `json:"secrets,omitempty"`
}

func (AgentProfileInput) String() string   { return "[REDACTED]" }
func (AgentProfileInput) GoString() string { return "[REDACTED]" }

// The read endpoint returns the JSON source as a string and no credentials.
type AgentProfileDocument struct {
	AgentProfileSettings
	Document string `json:"document"`
}

var agentSecretName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// AgentProfileReferences maps credential names to URLs without decoding model
// parameters into floating-point values. Control owns OpenCode validation.
func AgentProfileReferences(raw string) (map[string]string, error) {
	refs, _, err := parseAgentProfile(raw)
	return refs, err
}

// Control confirms the selected model ID, which may differ from its alias.
func parseAgentProfile(raw string) (map[string]string, string, error) {
	var doc struct {
		Model        string                     `json:"model"`
		DefaultAgent string                     `json:"default_agent"`
		Agents       map[string]json.RawMessage `json:"agents"`
		Providers    map[string]struct {
			Env    []string `json:"env"`
			Models map[string]struct {
				ModelID string `json:"modelID"`
			} `json:"models"`
			Settings struct {
				BaseURL string `json:"baseURL"`
			} `json:"settings"`
		} `json:"providers"`
	}
	if !ValidAgentJSONObject(raw) || json.Unmarshal([]byte(raw), &doc) != nil {
		return nil, "", errors.New("opencode_json must be one JSON object with unique keys")
	}
	name, model, _ := strings.Cut(doc.Model, "/")
	if _, ok := doc.Providers[name]; !ok || name == "" || model == "" || doc.DefaultAgent == "" || doc.Agents[doc.DefaultAgent] == nil {
		return nil, "", errors.New("opencode_json must select a model from providers and a default_agent from agents")
	}
	refs := make(map[string]string)
	for _, p := range doc.Providers {
		if len(p.Env) > 1 || len(p.Env) == 1 && !agentSecretName.MatchString(p.Env[0]) {
			return nil, "", errors.New("each OpenCode provider env must contain at most one credential name")
		}
		target, err := NormalizeProviderBaseURL(p.Settings.BaseURL)
		if err != nil || target == "" {
			return nil, "", errors.New("each OpenCode provider requires a valid HTTP(S) baseURL without credentials, query or fragment")
		}
		if len(p.Env) == 1 {
			key := p.Env[0]
			if previous, ok := refs[key]; ok && previous != target {
				return nil, "", errors.New("an OpenCode credential name can only be bound to one destination")
			}
			refs[key] = target
		}
	}
	if override := doc.Providers[name].Models[model].ModelID; override != "" {
		model = override
	}
	return refs, model, nil
}

func (s AgentProfileSettings) Validate() error {
	if !validResponseID(s.ID) || s.TeamID != nil && !validResponseID(*s.TeamID) || s.Revision < 0 || s.Revision >= 1<<62 {
		return errors.New("invalid agent profile UUID, scope or revision")
	}
	if s.MaxTokens < 256 && s.MaxTokens != -1 && s.MaxTokens != 0 || s.MaxTools < -1 || s.TimeoutSeconds < 0 || s.TimeoutSeconds > 120 {
		return errors.New("invalid agent profile budget or timeout")
	}
	return ValidateAgentProfileGrants(s.Grants)
}

func ValidateAgentProfileGrants(grants map[string][]string) error {
	for server, tools := range grants {
		if !agentMCPName.MatchString(server) || len(tools) == 0 {
			return errors.New("profile grants require an MCP server name and at least one tool per server")
		}
		seen := map[string]bool{}
		for _, tool := range tools {
			if seen[tool] || !agentMCPToolName.MatchString(tool) {
				return errors.New("each profile grant must contain distinct valid MCP tool names")
			}
			seen[tool] = true
		}
	}
	return nil
}

func (in AgentProfileInput) validateAndSelectModel() (string, error) {
	if err := in.AgentProfileSettings.Validate(); err != nil {
		return "", err
	}
	refs, model, err := parseAgentProfile(string(in.OpenCode))
	if err != nil {
		return "", err
	}
	for key, value := range in.Secrets {
		if refs[key] == "" || value == "" || !validAgentToken(value) {
			return "", errors.New("profile secrets must match OpenCode env references and contain 1–4096 visible ASCII characters")
		}
	}
	if in.Revision == 0 && len(refs) != len(in.Secrets) {
		return "", errors.New("creation requires credentials for all OpenCode env references")
	}
	body, err := json.Marshal(in)
	if err != nil || len(body) > 1<<20 {
		return "", errors.New("the complete encoded agent profile must fit in 1 MiB")
	}
	return model, nil
}

func (c *Client) GetAgentProfile(ctx context.Context, id string) (AgentProfileDocument, error) {
	var out AgentProfileDocument
	if !validResponseID(id) {
		return out, errors.New("invalid agent profile UUID")
	}
	body, status, err := c.unversionedJSONRequest(ctx, http.MethodGet, agentProfilesPath+"/"+id, nil)
	if err != nil {
		return out, err
	}
	if status != http.StatusOK || !ValidAgentJSONObject(string(body)) || json.Unmarshal(body, &out) != nil || out.ID != id || out.Revision < 1 || out.MaxTokens == 0 || out.MaxTools == 0 || out.TimeoutSeconds == 0 || out.Validate() != nil {
		return AgentProfileDocument{}, errors.New("OnPager returned an incomplete or inconsistent agent profile")
	}
	if _, err := AgentProfileReferences(out.Document); err != nil {
		return AgentProfileDocument{}, errors.New("OnPager returned an invalid OpenCode profile document")
	}
	return out, nil
}

type agentProfileInfo struct {
	ID       string   `json:"id"`
	TeamID   *string  `json:"team_id"`
	Revision *int64   `json:"revision"`
	Enabled  bool     `json:"enabled"`
	Model    string   `json:"model"`
	Tools    []string `json:"tools"`
}

func (v agentProfileInfo) confirms(in AgentProfileInput, revision int64) bool {
	if v.ID != in.ID || !sameOptionalID(v.TeamID, in.TeamID) || v.Revision == nil || *v.Revision != revision || !v.Enabled || v.Model == "" || v.Tools == nil {
		return false
	}
	var tools []string
	for server, names := range in.Grants {
		for _, name := range names {
			tools = append(tools, server+"."+name)
		}
	}
	slices.Sort(tools)
	slices.Sort(v.Tools)
	return slices.Equal(tools, v.Tools)
}

// SaveAgentProfile validates the same complete payload locally in Control
// before publication. Validation never reserves the revision or checks the model.
func (c *Client) SaveAgentProfile(ctx context.Context, in AgentProfileInput) (AgentRevisionReceipt, error) {
	var result AgentRevisionReceipt
	model, err := in.validateAndSelectModel()
	if err != nil {
		return result, err
	}
	for i, route := range []string{agentProfilesPath + "/validate", agentProfilesPath} {
		body, status, err := c.unversionedJSONRequest(ctx, http.MethodPost, route, in)
		if i == 1 {
			result = agentWriteOutcome(status)
		}
		if err != nil {
			return result, err
		}
		var info agentProfileInfo
		if status != http.StatusOK || !ValidAgentJSONObject(string(body)) || json.Unmarshal(body, &info) != nil || !info.confirms(in, in.Revision+int64(i)) || info.Model != model {
			return result, errors.New("OnPager returned an inconsistent agent profile validation or save receipt")
		}
		if result.Committed {
			result.Revision = *info.Revision
		}
	}
	return result, nil
}

func (c *Client) DisableAgentProfile(ctx context.Context, id string, revision int64) error {
	if !validResponseID(id) || revision < 1 || revision >= 1<<62 {
		return errors.New("disabling a profile requires its UUID and saved revision")
	}
	_, err := c.agentRevisionWrite(ctx, http.MethodPost, agentProfilesPath+"/"+id+"/disable", map[string]int64{"revision": revision}, revision)
	return err
}
