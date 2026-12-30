package client

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// AlertFilterInput publishes the desired content and active state atomically.
// Active is always serialized, including false, to support inactive owners.
type AlertFilterInput struct {
	CELSource string `json:"cel_source"`
	Active    bool   `json:"active"`
}
type AlertFilter struct {
	TargetKind string `json:"target_kind"`
	TargetID   string `json:"target_id"`
	Revision   int64  `json:"revision"`
	CELSource  string `json:"cel_source"`
	Active     bool   `json:"active"`
}

func routingFilterPath(kind, id string) (string, error) {
	switch kind {
	case "team":
		return teamPath(id) + "/alert-filter", nil
	case "service":
		return servicePath(id) + "/alert-filter", nil
	}
	return "", errors.New("invalid alert-filter scope")
}
func filterValidate(v AlertFilter, kind, id string) error {
	if v.TargetKind != kind || v.TargetID != id || !validResponseID(v.TargetID) || v.Revision < 1 || strings.TrimSpace(v.CELSource) == "" {
		return errors.New("OnPager returned an incomplete alert filter or unexpected identity")
	}
	return nil
}
func (c *Client) GetAlertFilter(ctx context.Context, kind, id string) (AlertFilter, error) {
	var out AlertFilter
	p, e := routingFilterPath(kind, id)
	if e != nil {
		return out, e
	}
	e = c.json(ctx, http.MethodGet, p, nil, &out, 0)
	if e == nil {
		e = filterValidate(out, kind, id)
	}
	return out, e
}
func (c *Client) PublishAlertFilter(ctx context.Context, kind, id string, in AlertFilterInput) (AlertFilter, error) {
	var out AlertFilter
	p, e := routingFilterPath(kind, id)
	if e != nil {
		return out, e
	}
	e = c.json(ctx, http.MethodPost, p+"/revisions", in, &out, 0)
	if e == nil {
		e = filterValidate(out, kind, id)
	}
	return out, e
}
func (c *Client) DisableAlertFilter(ctx context.Context, kind, id string) error {
	p, e := routingFilterPath(kind, id)
	if e != nil {
		return e
	}
	return allowAbsent(c.json(ctx, http.MethodPost, p+"/disable", nil, nil, 0))
}

type EscalationRuleInput struct {
	Name               string `json:"name"`
	CELSource          string `json:"cel_source"`
	ChainID            string `json:"chain_id"`
	Active             bool   `json:"active"`
	ThresholdScope     string `json:"threshold_scope"`
	MinCount           int64  `json:"min_count"`
	DistinctLabel      string `json:"distinct_label"`
	AllowAfterGroupAck bool   `json:"allow_after_group_ack"`
}
type EscalationRule struct {
	RuleID   string `json:"rule_id"`
	TeamID   string `json:"team_id"`
	Revision int64  `json:"revision"`
	// ActivePresent distinguishes a returned false from an omitted create field.
	ActivePresent bool `json:"-"`
	EscalationRuleInput
}

func routingRulePath(team, id string) string {
	p := teamPath(team) + "/escalation-rules"
	if id != "" {
		p += "/" + url.PathEscape(id)
	}
	return p
}
func ruleValidate(v EscalationRule, team, id string) error {
	if (v.ThresholdScope != "team" && v.ThresholdScope != "group") || (v.ThresholdScope == "team" && v.AllowAfterGroupAck) || v.MinCount < 1 || v.MinCount > 2147483647 || !validResponseID(v.RuleID) || v.TeamID != team || (id != "" && v.RuleID != id) || !validResponseID(v.ChainID) || v.Revision < 1 || strings.TrimSpace(v.Name) == "" || strings.TrimSpace(v.CELSource) == "" {
		return errors.New("OnPager returned an incomplete escalation rule or unexpected identity")
	}
	return nil
}

// False and the empty label are meaningful settings. Require the complete
// publication on every read so a malformed response cannot reset a threshold.
func (c *Client) escalationRule(ctx context.Context, method, route, team, id string, input *EscalationRuleInput) (EscalationRule, error) {
	var receipt struct {
		EscalationRule
		Active             *bool   `json:"active"`
		DistinctLabel      *string `json:"distinct_label"`
		AllowAfterGroupAck *bool   `json:"allow_after_group_ack"`
	}
	var body any
	if input != nil {
		body = input
	}
	err := c.json(ctx, method, route, body, &receipt, 0)
	out := receipt.EscalationRule
	if receipt.Active != nil {
		out.Active, out.ActivePresent = *receipt.Active, true
	}
	if receipt.DistinctLabel != nil {
		out.DistinctLabel = *receipt.DistinctLabel
	}
	if receipt.AllowAfterGroupAck != nil {
		out.AllowAfterGroupAck = *receipt.AllowAfterGroupAck
	}
	if err == nil && (!out.ActivePresent || receipt.DistinctLabel == nil || receipt.AllowAfterGroupAck == nil) {
		err = errors.New("OnPager omitted escalation rule settings")
	}
	if err == nil {
		err = ruleValidate(out, team, id)
	}
	return out, err
}

func (c *Client) CreateEscalationRule(ctx context.Context, team string, in EscalationRuleInput) (EscalationRule, error) {
	return c.escalationRule(ctx, http.MethodPost, routingRulePath(team, ""), team, "", &in)
}
func (c *Client) PublishEscalationRule(ctx context.Context, team, id string, in EscalationRuleInput) (EscalationRule, error) {
	return c.escalationRule(ctx, http.MethodPost, routingRulePath(team, id)+"/revisions", team, id, &in)
}
func (c *Client) GetEscalationRule(ctx context.Context, team, id string) (EscalationRule, error) {
	return c.escalationRule(ctx, http.MethodGet, routingRulePath(team, id), team, id, nil)
}
func (c *Client) DisableEscalationRule(ctx context.Context, team, id string) error {
	return allowAbsent(c.json(ctx, http.MethodPost, routingRulePath(team, id)+"/disable", nil, nil, 0))
}
