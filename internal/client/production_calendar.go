package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"time"
)

// A year can exist from synchronization alone. Only HasManual identifies a
// declaration, including one with no overrides and the default weekend pattern.
type ProductionCalendarKey struct {
	Country string `json:"country_code"`
	Year    int64  `json:"year"`
}
type ProductionDay struct {
	Date string `json:"date"`
	Kind string `json:"kind"`
}
type ManualCalendar struct {
	WeekendDays []int64         `json:"weekend_days"`
	ManualDays  []ProductionDay `json:"manual_days"`
}
type ProductionCalendar struct {
	ProductionCalendarKey
	ManualCalendar
	Revision   int64           `json:"revision"`
	HasManual  bool            `json:"has_manual"`
	HasSource  bool            `json:"has_source"`
	SourceDays []ProductionDay `json:"source_days"`
}

var productionCode = regexp.MustCompile(`^[A-Z][A-Z0-9_-]{1,15}$`)

func (k ProductionCalendarKey) Valid() bool {
	return productionCode.MatchString(k.Country) && k.Year >= 1 && k.Year <= 9999
}
func (k ProductionCalendarKey) route() string {
	return fmt.Sprintf("/v1/production-calendars/%d/configuration?country=%s", k.Year, k.Country)
}

func validateProductionDays(year int64, days []ProductionDay) error {
	if days == nil || len(days) > 366 {
		return errors.New("expected an array of up to 366 calendar dates")
	}
	seen := map[string]bool{}
	for _, day := range days {
		d, err := time.Parse(time.DateOnly, day.Date)
		if err != nil || int64(d.Year()) != year || seen[day.Date] {
			return errors.New("use unique YYYY-MM-DD dates in the configured year")
		}
		seen[day.Date] = true
		switch day.Kind {
		case "working", "non_working", "shortened":
		default:
			return errors.New("day kind must be working, non_working or shortened")
		}
	}
	return nil
}
func (m ManualCalendar) Validate(k ProductionCalendarKey) error {
	if !k.Valid() {
		return errors.New("use a canonical uppercase country code and a year from 1 through 9999")
	}
	if m.WeekendDays == nil {
		return errors.New("weekend_days must be a set, which may be empty")
	}
	var seen [8]bool
	for _, d := range m.WeekendDays {
		if d < 1 || d > 7 || seen[d] {
			return errors.New("weekend_days must contain unique weekday numbers from 1 through 7")
		}
		seen[d] = true
	}
	return validateProductionDays(k.Year, m.ManualDays)
}

func productionTag(revision int64) string {
	if revision == 0 {
		return ""
	}
	return fmt.Sprintf(`"%d"`, revision)
}

func (c *Client) GetProductionCalendar(ctx context.Context, key ProductionCalendarKey) (ProductionCalendar, error) {
	var out ProductionCalendar
	if !key.Valid() {
		return out, errors.New("invalid production calendar key")
	}
	var headers http.Header
	data, status, err := c.rawJSONRequestHeaders(ctx, http.MethodGet, key.route(), nil, "", &headers)
	if err != nil {
		return out, err
	}
	// A missing flag must never be treated as confirmation of absence.
	var flags struct {
		Manual   *bool  `json:"has_manual"`
		Source   *bool  `json:"has_source"`
		Revision *int64 `json:"revision"`
	}
	if status != http.StatusOK || json.Unmarshal(data, &out) != nil || json.Unmarshal(data, &flags) != nil ||
		flags.Manual == nil || flags.Source == nil || flags.Revision == nil || out.ProductionCalendarKey != key ||
		out.Revision < 0 || (out.HasManual || out.HasSource) && out.Revision == 0 || headers.Get("ETag") != productionTag(out.Revision) ||
		out.Validate(key) != nil || validateProductionDays(key.Year, out.SourceDays) != nil ||
		!out.HasManual && len(out.ManualDays) > 0 || out.HasSource != (len(out.SourceDays) > 0) {
		return ProductionCalendar{}, errors.New("OnPager returned an incomplete or inconsistent production calendar configuration")
	}
	return out, nil
}

// POST is create-only. PUT requires the revision saved in state. Both return
// only a revision, so keep the commit status even for a malformed receipt.
type ProductionCalendarReceipt struct {
	Revision  int64 `json:"revision"`
	Committed bool  `json:"-"`
}

func (c *Client) SaveProductionCalendar(ctx context.Context, k ProductionCalendarKey, revision int64, in ManualCalendar) (ProductionCalendarReceipt, error) {
	var out ProductionCalendarReceipt
	if err := in.Validate(k); err != nil {
		return out, err
	}
	if revision < 0 {
		return out, errors.New("invalid production calendar revision")
	}
	method, want := http.MethodPost, http.StatusCreated
	if revision > 0 {
		method, want = http.MethodPut, http.StatusOK
	}
	var headers http.Header
	data, status, err := c.rawJSONRequestHeaders(ctx, method, k.route(), in, productionTag(revision), &headers)
	out.Committed = status == want
	if err != nil {
		return out, err
	}
	if !out.Committed || json.Unmarshal(data, &out) != nil || out.Revision < 1 || out.Revision < revision || headers.Get("ETag") != productionTag(out.Revision) {
		out.Revision = 0
		return out, errors.New("OnPager returned an invalid production calendar receipt")
	}
	return out, nil
}

func (c *Client) DeleteProductionCalendar(ctx context.Context, k ProductionCalendarKey, revision int64) error {
	if !k.Valid() || revision <= 0 {
		return errors.New("a valid production calendar and saved revision are required")
	}
	data, status, err := c.rawJSONRequest(ctx, http.MethodDelete, k.route(), nil, productionTag(revision))
	if err == nil && status == http.StatusNoContent && len(data) == 0 {
		return nil
	}
	if status >= 300 || ctx.Err() != nil {
		return err
	}
	// Confirm an ambiguous response by reading this exact year, without
	// retrying a deletion against a potentially newer declaration.
	current, readErr := c.GetProductionCalendar(ctx, k)
	if readErr != nil {
		return readErr
	}
	if !current.HasManual {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.New("OnPager did not confirm removal of the manual production calendar")
}
