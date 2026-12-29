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

// TeamAgentScenario represents a stored binding, even on a disabled profile. Only an explicit override
// has a prompt that the team resource owns.
type TeamAgentScenario struct {
	ProfileEnabled   bool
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
	if !validResponseID(team) || !validResponseID(id) {
		return TeamAgentScenario{}, errors.New("invalid investigation scenario or team UUID")
	}
	// The effective scenario list omits disabled profiles, including bindings
	// that own a team instruction and still block protected publication.
	raw, status, err := c.unversionedJSONRequest(ctx, http.MethodGet, teamPath(team)+"/agent/scenarios/"+id, nil)
	if err != nil {
		return TeamAgentScenario{}, err
	}
	var wire struct {
		ID               string          `json:"id"`
		Revision         int64           `json:"revision"`
		OverrideRevision *int64          `json:"override_revision"`
		Customizable     *bool           `json:"customizable"`
		ProfileEnabled   *bool           `json:"profile_enabled"`
		Inherited        *bool           `json:"inherited"`
		Prompt           json.RawMessage `json:"prompt"`
	}
	if status != http.StatusOK || !ValidAgentJSONObject(string(raw)) || json.Unmarshal(raw, &wire) != nil || wire.ID != id ||
		wire.Revision < 1 || wire.OverrideRevision == nil || *wire.OverrideRevision < 0 ||
		wire.Customizable == nil || wire.ProfileEnabled == nil || wire.Inherited == nil {
		return TeamAgentScenario{}, errors.New("OnPager returned an incomplete or invalid team scenario binding")
	}
	out := TeamAgentScenario{Revision: wire.Revision, OverrideRevision: *wire.OverrideRevision, Customizable: *wire.Customizable, ProfileEnabled: *wire.ProfileEnabled, Inherited: *wire.Inherited}
	if out.Inherited {
		if len(wire.Prompt) != 0 {
			return TeamAgentScenario{}, errors.New("OnPager returned a prompt for an inherited team scenario")
		}
	} else if out.OverrideRevision == 0 || !out.Customizable || json.Unmarshal(wire.Prompt, &out.Prompt) != nil || !ValidAgentPrompt(out.Prompt) {
		return TeamAgentScenario{}, errors.New("OnPager returned an invalid explicit team instruction")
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
