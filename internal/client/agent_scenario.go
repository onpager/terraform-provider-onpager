package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"
)

const agentScenariosPath = "/v1/agent/scenarios"

type AgentScenario struct {
	Name         string   `json:"name"`
	Revision     int64    `json:"revision"`
	Enabled      bool     `json:"enabled"`
	Customizable bool     `json:"customizable"`
	Profiles     []string `json:"profiles"`
	Prompt       string   `json:"prompt"`
	ChatMode     string   `json:"chat_mode"`
}

// TeamAgentScenario represents a visible binding. Only an explicit override
// has a prompt that the team resource owns.
type TeamAgentScenario struct {
	Revision         int64
	OverrideRevision int64
	Customizable     bool
	Inherited        bool
	Prompt           string
}

func (AgentScenario) String() string       { return "[REDACTED]" }
func (AgentScenario) GoString() string     { return "[REDACTED]" }
func (TeamAgentScenario) String() string   { return "[REDACTED]" }
func (TeamAgentScenario) GoString() string { return "[REDACTED]" }

var agentScenarioName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

func ValidAgentScenarioName(name string) bool { return agentScenarioName.MatchString(name) }

func ValidAgentPrompt(prompt string) bool {
	return strings.TrimSpace(prompt) != "" && len(prompt) <= 8192 && utf8.ValidString(prompt)
}

func (v AgentScenario) valid() bool {
	if !ValidAgentScenarioName(v.Name) || !ValidAgentPrompt(v.Prompt) || v.Profiles == nil || len(v.Profiles) > 100 || v.Enabled && len(v.Profiles) == 0 {
		return false
	}
	switch v.ChatMode {
	case "off", "link", "summary", "answer":
	default:
		return false
	}
	seen := make(map[string]bool, len(v.Profiles))
	for _, id := range v.Profiles {
		if !validResponseID(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func (c *Client) GetAgentScenario(ctx context.Context, id string) (AgentScenario, bool, error) {
	raw, found, err := agentItem(ctx, c, agentScenariosPath, id)
	if err != nil || !found {
		return AgentScenario{}, false, err
	}
	var wire struct {
		AgentScenario
		Enabled      *bool `json:"enabled"`
		Customizable *bool `json:"customizable"`
	}
	if json.Unmarshal(raw, &wire) != nil || wire.Enabled == nil || wire.Customizable == nil || wire.Revision < 1 {
		return AgentScenario{}, false, errors.New("OnPager returned an incomplete shared investigation scenario")
	}
	v := wire.AgentScenario
	v.Enabled, v.Customizable = *wire.Enabled, *wire.Customizable
	if !v.valid() {
		return AgentScenario{}, false, errors.New("OnPager returned an invalid shared investigation scenario")
	}
	return v, true, nil
}

func (c *Client) PutAgentScenario(ctx context.Context, id string, in AgentScenario) (AgentRevisionReceipt, error) {
	if !validResponseID(id) || !in.valid() || in.Revision < 0 || in.Revision >= 1<<62 {
		return AgentRevisionReceipt{}, errors.New("invalid scenario identity, definition or publication revision")
	}
	// The unprotected API operation clears every team override, even on disable.
	body := struct {
		AgentScenario
		ProtectOverrides bool `json:"protect_overrides"`
	}{in, true}
	return c.agentRevisionWrite(ctx, http.MethodPut, agentScenariosPath+"/"+id, body, in.Revision)
}

func (c *Client) GetTeamAgentScenario(ctx context.Context, team, id string) (TeamAgentScenario, error) {
	if !validResponseID(team) {
		return TeamAgentScenario{}, errors.New("invalid investigation scenario team UUID")
	}
	raw, found, err := agentItem(ctx, c, teamPath(team)+"/agent/scenarios", id)
	if err != nil {
		return TeamAgentScenario{}, err
	}
	if !found {
		// Only enabled profiles are visible. A disabled one can still hold an
		// override and block a protected publication of the shared scenario.
		return TeamAgentScenario{}, errors.New("the team scenario is unavailable. Check that the scenario and its assigned team profile are enabled. A hidden override may still exist")
	}
	var wire struct {
		Name             string `json:"name"`
		Revision         int64  `json:"revision"`
		OverrideRevision *int64 `json:"override_revision"`
		Customizable     *bool  `json:"customizable"`
		Inherited        *bool  `json:"inherited"`
		Prompt           string `json:"prompt"`
	}
	if json.Unmarshal(raw, &wire) != nil || !ValidAgentScenarioName(wire.Name) || !ValidAgentPrompt(wire.Prompt) ||
		wire.Revision < 1 || wire.Customizable == nil || wire.Inherited == nil || wire.OverrideRevision == nil || *wire.OverrideRevision < 0 ||
		!*wire.Inherited && (*wire.OverrideRevision == 0 || !*wire.Customizable) {
		return TeamAgentScenario{}, errors.New("OnPager returned an incomplete or invalid team investigation scenario")
	}
	out := TeamAgentScenario{Revision: wire.Revision, OverrideRevision: *wire.OverrideRevision, Customizable: *wire.Customizable, Inherited: *wire.Inherited}
	if !out.Inherited {
		out.Prompt = wire.Prompt
	}
	return out, nil
}

func (c *Client) PutTeamAgentScenario(ctx context.Context, team, id string, revision, overrideRevision int64, prompt string) (AgentRevisionReceipt, error) {
	if !validResponseID(team) || !validResponseID(id) || revision <= 0 || overrideRevision < 0 || prompt != "" && !ValidAgentPrompt(prompt) {
		return AgentRevisionReceipt{}, errors.New("invalid team scenario identity, prompt or revisions")
	}
	body := struct {
		Revision         int64  `json:"revision"`
		OverrideRevision int64  `json:"override_revision"`
		Prompt           string `json:"prompt"`
	}{revision, overrideRevision, prompt}
	return c.agentRevisionWrite(ctx, http.MethodPut, teamPath(team)+"/agent/scenarios/"+id, body, overrideRevision)
}
