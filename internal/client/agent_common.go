package client

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Control exposes agent servers and scenarios through UUID-filtered pages.
// Only a complete, empty result confirms no visible item. A 404 for this
// collection is an error, just like missing permissions or a partial response.
func agentItem(ctx context.Context, c *Client, route, id string) (json.RawMessage, bool, error) {
	if !validResponseID(id) {
		return nil, false, errors.New("invalid agent configuration UUID")
	}
	filter, err := json.Marshal([]exactFilter{{Field: "id", Op: "equal", Value: id}})
	if err != nil {
		return nil, false, err
	}
	query := url.Values{"limit": {"2"}, "filter": {string(filter)}}
	raw, status, err := c.unversionedJSONRequest(ctx, http.MethodGet, route+"?"+query.Encode(), nil)
	if err != nil {
		return nil, false, err
	}
	var page struct {
		Items   []json.RawMessage `json:"items"`
		HasMore *bool             `json:"has_more"`
	}
	if status != http.StatusOK || !jsontext.Value(raw).IsValid() || json.Unmarshal(raw, &page) != nil || page.Items == nil || page.HasMore == nil || *page.HasMore || len(page.Items) > 1 {
		return nil, false, errors.New("OnPager returned an incomplete or ambiguous agent configuration page")
	}
	if len(page.Items) == 0 {
		return nil, false, nil
	}
	var item struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(page.Items[0], &item) != nil || item.ID != id {
		return nil, false, errors.New("OnPager returned an unexpected agent configuration identity")
	}
	return page.Items[0], true, nil
}

// ValidAgentJSONObject rejects ambiguous documents, including duplicate keys
// at any nesting level, before they can change meaning during a round trip.
func ValidAgentJSONObject(raw string) bool {
	value := jsontext.Value(raw)
	return value.Kind() == '{' && value.IsValid()
}

// AgentJSONEqual preserves array order and exact numeric values. Full JSON
// canonicalization would round large integers in user-supplied parameters.
func AgentJSONEqual(a, b string) bool {
	x, y := jsontext.Value(a), jsontext.Value(b)
	for _, v := range []*jsontext.Value{&x, &y} {
		if v.Kind() != '{' || v.Format(jsontext.ReorderRawObjects(true)) != nil {
			return false
		}
	}
	if bytes.Equal(x, y) {
		return true
	}
	left, right := jsontext.NewDecoder(bytes.NewReader(x)), jsontext.NewDecoder(bytes.NewReader(y))
	for {
		l, le := left.ReadToken()
		r, re := right.ReadToken()
		if le != nil || re != nil {
			return le == io.EOF && re == io.EOF
		}
		if l.Kind() != r.Kind() {
			return false
		}
		if l.String() != r.String() && (l.Kind() != jsontext.KindNumber || !agentNumbersEqual(l.String(), r.String())) {
			return false
		}
	}
}

// Compare two valid JSON numbers without expanding powers of ten or parsing
// through float64. An out-of-range exponent cannot establish equivalence.
func agentNumbersEqual(a, b string) bool {
	if a == b {
		return true
	}
	decimal := func(raw string) (string, int64, bool) {
		mantissa, power, _ := strings.Cut(strings.ToLower(raw), "e")
		var exponent int64
		if power != "" {
			var err error
			exponent, err = strconv.ParseInt(power, 10, 32)
			if err != nil {
				return "", 0, false
			}
		}
		mantissa, negative := strings.CutPrefix(mantissa, "-")
		whole, fraction, _ := strings.Cut(mantissa, ".")
		digits := strings.TrimLeft(whole+fraction, "0")
		if digits == "" {
			return "0", 0, true
		}
		significant := strings.TrimRight(digits, "0")
		exponent += int64(len(digits) - len(significant) - len(fraction))
		if negative {
			significant = "-" + significant
		}
		return significant, exponent, true
	}
	x, xp, xok := decimal(a)
	y, yp, yok := decimal(b)
	return xok && yok && x == y && xp == yp
}

// AgentRevisionReceipt distinguishes accepted writes (even with a malformed
// receipt) from rejected writes and requests whose outcome is unknown.
type AgentRevisionReceipt struct {
	Revision  int64
	Committed bool
	Uncertain bool
}

func agentWriteOutcome(status int) AgentRevisionReceipt {
	return AgentRevisionReceipt{
		Committed: status >= 200 && status < 300,
		Uncertain: status == 0 || status >= 500,
	}
}

func (c *Client) agentRevisionWrite(ctx context.Context, method, route string, input any, previous int64) (AgentRevisionReceipt, error) {
	raw, status, err := c.unversionedJSONRequest(ctx, method, route, input)
	receipt := agentWriteOutcome(status)
	if err != nil {
		return receipt, err
	}
	var body struct {
		Revision int64 `json:"revision"`
	}
	if status != http.StatusOK || !jsontext.Value(raw).IsValid() || json.Unmarshal(raw, &body) != nil || body.Revision <= 0 || body.Revision != previous+1 {
		return receipt, errors.New("OnPager returned an invalid agent configuration revision receipt")
	}
	receipt.Revision = body.Revision
	return receipt, nil
}
