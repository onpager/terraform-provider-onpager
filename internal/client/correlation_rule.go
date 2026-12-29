package client

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"math"
	"net/http"
	"reflect"
	"strings"
	"unicode/utf8"
)

// CorrelationRuleInput is the complete POST and PATCH declaration, including
// empty arrays, explicit false values and zero limits. Global rules omit team_id.
type CorrelationRuleInput struct {
	Name               string   `json:"name"`
	TeamID             *string  `json:"team_id,omitempty"`
	AllIntegrations    bool     `json:"all_integrations"`
	IntegrationIDs     []string `json:"integration_ids"`
	Expression         string   `json:"expression"`
	Fields             []string `json:"fields"`
	IncludeService     bool     `json:"include_service"`
	WindowMinutes      int64    `json:"window_minutes"`
	Enabled            bool     `json:"enabled"`
	GroupingEnabled    bool     `json:"grouping_enabled"`
	GroupingMaxMinutes int64    `json:"grouping_max_minutes"`
	GroupingPriority   int64    `json:"grouping_priority"`
}

type CorrelationRule struct {
	CorrelationRuleInput
	ID        string `json:"id"`
	Revision  int64  `json:"revision"`
	Committed bool   `json:"-"`
}

func (c *Client) CreateCorrelationRule(ctx context.Context, in CorrelationRuleInput) (CorrelationRule, error) {
	return c.correlationRule(ctx, http.MethodPost, "", 0, &in)
}
func (c *Client) GetCorrelationRule(ctx context.Context, id string) (CorrelationRule, error) {
	return c.correlationRule(ctx, http.MethodGet, id, 0, nil)
}
func (c *Client) UpdateCorrelationRule(ctx context.Context, id string, revision int64, in CorrelationRuleInput) (CorrelationRule, error) {
	return c.correlationRule(ctx, http.MethodPatch, id, revision, &in)
}
func (c *Client) DeleteCorrelationRule(ctx context.Context, id string, revision int64) error {
	_, err := c.correlationRule(ctx, http.MethodDelete, id, revision, nil)
	return allowAbsent(err)
}
func (c *Client) correlationRule(ctx context.Context, method, id string, revision int64, in *CorrelationRuleInput) (CorrelationRule, error) {
	var out CorrelationRule
	route, tag := "/v1/correlation-rules", ""
	if method != http.MethodPost {
		if !validResponseID(id) {
			return out, errors.New("a canonical nonzero correlation rule UUID is required")
		}
		route += "/" + id
	}
	if method == http.MethodPatch || method == http.MethodDelete {
		if revision < 1 {
			return out, errors.New("refresh the correlation rule to obtain its own positive revision before editing or deleting it")
		}
		tag = fmt.Sprintf(`"%d"`, revision)
	}
	var body any
	if in != nil {
		if err := in.Validate(); err != nil {
			return out, err
		}
		body = in
	}
	var headers http.Header
	raw, status, err := c.rawJSONRequestHeaders(ctx, method, route, body, tag, &headers)
	out.Committed = in != nil && status >= 200 && status < 300
	if err != nil {
		return out, err
	}
	if method == http.MethodDelete {
		if status != http.StatusNoContent || len(raw) != 0 {
			return out, errors.New("OnPager did not confirm correlation rule deletion with HTTP 204")
		}
		return out, nil
	}
	want := http.StatusOK
	if method == http.MethodPost {
		want = http.StatusCreated
	}
	var fields map[string]json.RawMessage
	if status != want || !jsontext.Value(raw).IsValid() || json.Unmarshal(raw, &fields) != nil {
		return out, errors.New("OnPager returned an invalid correlation rule response")
	}
	// Preserve a committed identity even when the response cannot confirm
	// the declaration. Never promote a mismatched ETag to the next If-Match.
	if json.Unmarshal(fields["id"], &out.ID) != nil || !validResponseID(out.ID) || id != "" && out.ID != id {
		out.ID = ""
		return out, errors.New("OnPager returned an unexpected correlation rule UUID")
	}
	if json.Unmarshal(fields["revision"], &out.Revision) != nil || out.Revision < 1 || out.Revision < revision ||
		len(headers.Values("ETag")) != 1 || headers.Get("ETag") != fmt.Sprintf(`"%d"`, out.Revision) {
		out.Revision = 0
		return out, errors.New("OnPager returned an invalid correlation rule revision or ETag")
	}
	for _, k := range []string{"name", "all_integrations", "integration_ids", "expression", "fields", "include_service", "window_minutes", "enabled", "grouping_enabled", "grouping_max_minutes", "grouping_priority"} {
		if len(fields[k]) == 0 || string(fields[k]) == "null" {
			return out, fmt.Errorf("OnPager omitted correlation rule field %s", k)
		}
	}
	if string(fields["team_id"]) == "null" || json.Unmarshal(raw, &out.CorrelationRuleInput) != nil || out.Validate() != nil {
		return out, errors.New("OnPager returned an invalid correlation rule declaration")
	}
	if in != nil && !reflect.DeepEqual(*in, out.CorrelationRuleInput) {
		return out, errors.New("OnPager did not confirm the requested correlation rule declaration")
	}
	return out, nil
}

// Validate checks the declaration without normalizing literal keys. Control
// checks CEL syntax and access to the selected team and integrations.
func (in CorrelationRuleInput) Validate() error {
	text := func(s string) bool {
		return utf8.ValidString(s) && strings.TrimSpace(s) != "" && !strings.ContainsRune(s, 0)
	}
	if !text(in.Name) || utf8.RuneCountInString(in.Name) > 200 {
		return errors.New("name must be nonblank and contain at most 200 characters without NUL")
	}
	if !text(in.Expression) || len(in.Expression) > 4096 {
		return errors.New("expression must be nonblank and contain at most 4096 UTF-8 bytes without NUL")
	}
	if in.TeamID != nil && !validResponseID(*in.TeamID) {
		return errors.New("team_id must be a nonzero canonical lowercase UUID")
	}
	if in.IncludeService && in.TeamID == nil {
		return errors.New("include_service requires team_id")
	}
	if in.IntegrationIDs == nil || len(in.IntegrationIDs) > 100 || in.AllIntegrations != (len(in.IntegrationIDs) == 0) {
		return errors.New("use an empty integration_ids list for all_integrations = true or supply 1 to 100 integration UUIDs for false")
	}
	ids := map[string]bool{}
	for _, id := range in.IntegrationIDs {
		if !validResponseID(id) || ids[id] {
			return errors.New("integration_ids must contain distinct nonzero canonical lowercase UUIDs")
		}
		ids[id] = true
	}
	if in.Fields == nil || len(in.Fields) > 16 || len(in.Fields) == 0 && !in.IncludeService {
		return errors.New("supply up to 16 fields and at least one unless include_service is true")
	}
	fields := map[string]bool{}
	for _, field := range in.Fields {
		if !text(field) || len(field) > 256 || fields[field] {
			return errors.New("fields must contain distinct nonblank label names of at most 256 UTF-8 bytes without NUL")
		}
		fields[field] = true
	}
	if in.WindowMinutes < 1 || in.WindowMinutes > 1440 {
		return errors.New("window_minutes must be between 1 and 1440")
	}
	if in.GroupingMaxMinutes != 0 && (!in.GroupingEnabled || in.GroupingMaxMinutes < in.WindowMinutes || in.GroupingMaxMinutes > 1440) {
		return errors.New("a nonzero grouping_max_minutes requires grouping_enabled = true and a value between window_minutes and 1440")
	}
	if in.GroupingPriority < 0 || in.GroupingPriority > math.MaxInt32 {
		return errors.New("grouping_priority must be between 0 and 2147483647")
	}
	return nil
}
