package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

const timeSettingsPath = "/v1/settings/time/configuration"

// TimeSettings distinguishes an explicit UTC declaration from inherited UTC
// through the Configured flag.
type TimeSettings struct {
	DefaultTimeZone string
	Configured      bool
	Revision        int64
}

type TimeSettingsReceipt struct {
	Revision  int64 `json:"revision"`
	Committed bool  `json:"-"`
}

func validTimeSettingsRevision(headers http.Header, revision int64) bool {
	tags := headers.Values("ETag")
	return revision > 0 && len(tags) == 1 && tags[0] == fmt.Sprintf(`"%d"`, revision)
}

func (c *Client) GetTimeSettings(ctx context.Context) (TimeSettings, error) {
	var headers http.Header
	data, status, err := c.rawJSONRequestHeaders(ctx, http.MethodGet, timeSettingsPath, nil, "", &headers)
	if err != nil {
		return TimeSettings{}, err
	}
	var body struct {
		DefaultTimeZone string `json:"default_time_zone"`
		Configured      *bool  `json:"configured"`
		Revision        int64  `json:"revision"`
	}
	if status != http.StatusOK || json.Unmarshal(data, &body) != nil || body.Configured == nil ||
		!validTimeSettingsRevision(headers, body.Revision) || ValidateTimezone(body.DefaultTimeZone) != nil ||
		(!*body.Configured && body.DefaultTimeZone != "UTC") {
		return TimeSettings{}, errors.New("OnPager returned incomplete or inconsistent tenant time settings")
	}
	return TimeSettings{DefaultTimeZone: body.DefaultTimeZone, Configured: *body.Configured, Revision: body.Revision}, nil
}

func (c *Client) CreateTimeSettings(ctx context.Context, zone string) (TimeSettingsReceipt, error) {
	return c.saveTimeSettings(ctx, 0, zone)
}

func (c *Client) ReplaceTimeSettings(ctx context.Context, revision int64, zone string) (TimeSettingsReceipt, error) {
	if revision <= 0 {
		return TimeSettingsReceipt{}, errors.New("refresh tenant time settings before replacing the declaration")
	}
	return c.saveTimeSettings(ctx, revision, zone)
}

func (c *Client) saveTimeSettings(ctx context.Context, revision int64, zone string) (TimeSettingsReceipt, error) {
	var receipt TimeSettingsReceipt
	if err := ValidateTimezone(zone); err != nil {
		return receipt, err
	}
	method, wantStatus, tag := http.MethodPost, http.StatusCreated, ""
	if revision > 0 {
		method, wantStatus, tag = http.MethodPut, http.StatusOK, fmt.Sprintf(`"%d"`, revision)
	}
	var headers http.Header
	input := map[string]string{"default_time_zone": zone}
	data, status, err := c.rawJSONRequestHeaders(ctx, method, timeSettingsPath, input, tag, &headers)
	receipt.Committed = status == wantStatus
	if err != nil {
		return receipt, err
	}
	// A no-op replacement keeps the revision. Never trust a stale or unverified
	// revision for a later reset, even after a confirmed write.
	if !receipt.Committed || json.Unmarshal(data, &receipt) != nil || receipt.Revision < revision ||
		!validTimeSettingsRevision(headers, receipt.Revision) {
		receipt.Revision = 0
		return receipt, errors.New("invalid tenant time settings receipt or ETag. Refresh the declaration before retrying")
	}
	return receipt, nil
}

func (c *Client) DeleteTimeSettings(ctx context.Context, revision int64) error {
	if revision <= 0 {
		return errors.New("refresh tenant time settings before resetting the declaration")
	}
	data, status, err := c.rawJSONRequest(ctx, http.MethodDelete, timeSettingsPath, nil, fmt.Sprintf(`"%d"`, revision))
	if err == nil && status == http.StatusNoContent && len(data) == 0 {
		return nil
	}
	if status >= 300 {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// After a lost response confirm absence without replaying DELETE against
	// the revision of a potentially new declaration, even another explicit UTC.
	v, readErr := c.GetTimeSettings(ctx)
	if readErr != nil {
		return readErr
	}
	if v.Configured {
		return errors.New("an explicit tenant time zone remains after an unconfirmed reset. Review a new plan before retrying")
	}
	return nil
}
