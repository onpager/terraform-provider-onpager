package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// A schedule contains local minutes in CalendarZone. Closed days are [].
type WorkCalendarInterval struct {
	Start string `json:"start"`
	End   string `json:"end"`
}
type WorkCalendarSchedule map[string][]WorkCalendarInterval
type WorkCalendarClock struct {
	StartTime       string `json:"start_time"`
	DurationSeconds int64  `json:"duration_seconds"`
}
type WorkCalendarInput struct {
	Name                      string               `json:"name"`
	CalendarZone              string               `json:"calendar_zone"`
	ShortenMinutes            int64                `json:"shorten_minutes"`
	BaseSchedule              WorkCalendarSchedule `json:"base_schedule"`
	WorkingWeekendSchedule    WorkCalendarSchedule `json:"working_weekend_schedule"`
	InheritProductionCalendar bool                 `json:"inherit_production_calendar"`
	ProductionCountryCode     string               `json:"production_country_code"`
}
type WorkCalendar struct {
	ID                string `json:"id"`
	TeamID            string `json:"team_id"`
	Revision          int64  `json:"revision"`
	AggregateRevision int64  `json:"aggregate_revision"`
	Retired           bool   `json:"retired"`
	WorkCalendarInput `json:"configuration"`
}
type WorkCalendarEntryInput struct {
	CalendarZone string             `json:"calendar_zone"`
	Name         string             `json:"name"`
	Effect       string             `json:"effect"`
	RuleType     string             `json:"rule_type"`
	StartDate    string             `json:"start_date,omitempty"`
	EndDate      string             `json:"end_date,omitempty"`
	StartsAt     string             `json:"starts_at,omitempty"`
	EndsAt       string             `json:"ends_at,omitempty"`
	Weekdays     []string           `json:"weekdays,omitempty"`
	Month        int64              `json:"month,omitempty"`
	Day          int64              `json:"day,omitempty"`
	Clock        *WorkCalendarClock `json:"clock,omitempty"`
}
type WorkCalendarEntry struct {
	ID                     string `json:"id"`
	CalendarID             string `json:"calendar_id"`
	Revision               int64  `json:"revision"`
	AggregateRevision      int64  `json:"aggregate_revision"`
	CalendarRetired        bool   `json:"calendar_retired"`
	WorkCalendarEntryInput `json:"configuration"`
}

func workCalendarPath(team, id string) string {
	p := teamPath(team) + "/work-calendars"
	if id != "" {
		p += "/" + url.PathEscape(id)
	}
	return p
}
func workCalendarEntryPath(team, calendar, id string) string {
	p := workCalendarPath(team, calendar) + "/entries"
	if id != "" {
		p += "/" + url.PathEscape(id)
	}
	return p
}

// The declaration ETag is the object's own revision. The parent aggregate
// can change independently whenever a sibling is edited.
func (c *Client) calendarRequest(ctx context.Context, method, route string, rev int64, input, output any) error {
	tag := ""
	if method == http.MethodPut || method == http.MethodDelete {
		if rev < 1 {
			return errors.New("a positive saved work calendar or entry revision is required")
		}
		tag = fmt.Sprintf(`"%d"`, rev)
	}
	if method != http.MethodDelete {
		route += "/declaration"
	}
	headers := make(http.Header)
	data, status, err := c.rawJSONRequestHeaders(ctx, method, route, input, tag, &headers)
	if err != nil {
		return err
	}
	if method == http.MethodDelete {
		if status != http.StatusNoContent || len(data) != 0 {
			return errors.New("OnPager did not confirm work calendar removal with HTTP 204")
		}
		return nil
	}
	// Check required zero-valued fields separately from their decoded values.
	var presence struct {
		Revision        int64 `json:"revision"`
		Retired         *bool `json:"retired"`
		CalendarRetired *bool `json:"calendar_retired"`
		Configuration   struct {
			Shorten *int64 `json:"shorten_minutes"`
			Inherit *bool  `json:"inherit_production_calendar"`
		} `json:"configuration"`
	}
	if json.Unmarshal(data, output) != nil || json.Unmarshal(data, &presence) != nil {
		return errors.New("OnPager returned invalid work calendar declaration JSON")
	}
	if presence.Revision < 1 || presence.Revision < rev || headers.Get("ETag") != fmt.Sprintf(`"%d"`, presence.Revision) {
		return errors.New("OnPager returned an invalid work calendar declaration revision or ETag")
	}
	if _, calendar := output.(*WorkCalendar); calendar {
		if presence.Retired == nil || presence.Configuration.Shorten == nil || presence.Configuration.Inherit == nil {
			return errors.New("OnPager returned incomplete work calendar settings")
		}
	} else if presence.CalendarRetired == nil {
		return errors.New("OnPager omitted the entry's parent retirement status")
	}
	return nil
}

func (c *Client) calendarDeclaration(ctx context.Context, method, team, id string, rev int64, input any) (WorkCalendar, error) {
	var out WorkCalendar
	if err := c.calendarRequest(ctx, method, workCalendarPath(team, id), rev, input, &out); err != nil {
		return out, err
	}
	if err := validateEntity(out.ID, out.Name, id); err != nil {
		return out, err
	}
	if out.TeamID != team || out.AggregateRevision < out.Revision || out.CalendarZone == "" || out.ProductionCountryCode == "" || len(out.BaseSchedule) != 7 || len(out.WorkingWeekendSchedule) != 2 || (method != http.MethodGet && out.Retired) {
		return out, errors.New("OnPager returned incomplete work calendar settings or unexpected owner")
	}
	return out, nil
}
func (c *Client) CreateWorkCalendar(ctx context.Context, team string, in WorkCalendarInput) (WorkCalendar, error) {
	return c.calendarDeclaration(ctx, http.MethodPost, team, "", 0, in)
}
func (c *Client) GetWorkCalendar(ctx context.Context, team, id string) (WorkCalendar, error) {
	return c.calendarDeclaration(ctx, http.MethodGet, team, id, 0, nil)
}
func (c *Client) UpdateWorkCalendar(ctx context.Context, team, id string, revision int64, in WorkCalendarInput) (WorkCalendar, error) {
	return c.calendarDeclaration(ctx, http.MethodPut, team, id, revision, in)
}
func (c *Client) ArchiveWorkCalendar(ctx context.Context, team, id string, revision int64) error {
	return allowAbsent(c.calendarRequest(ctx, http.MethodDelete, workCalendarPath(team, id), revision, nil, nil))
}
func (c *Client) entryDeclaration(ctx context.Context, method, team, calendar, id string, rev int64, input any) (WorkCalendarEntry, error) {
	var out WorkCalendarEntry
	if err := c.calendarRequest(ctx, method, workCalendarEntryPath(team, calendar, id), rev, input, &out); err != nil {
		return out, err
	}
	if err := validateEntity(out.ID, out.Name, id); err != nil {
		return out, err
	}
	if out.CalendarID != calendar || out.AggregateRevision < out.Revision || out.CalendarZone == "" || out.RuleType == "" || out.Effect == "" {
		return out, errors.New("OnPager returned an incomplete calendar entry or unexpected owner")
	}
	return out, nil
}
func (c *Client) CreateWorkCalendarEntry(ctx context.Context, team, calendar string, in WorkCalendarEntryInput) (WorkCalendarEntry, error) {
	return c.entryDeclaration(ctx, http.MethodPost, team, calendar, "", 0, in)
}
func (c *Client) GetWorkCalendarEntry(ctx context.Context, team, calendar, id string) (WorkCalendarEntry, error) {
	return c.entryDeclaration(ctx, http.MethodGet, team, calendar, id, 0, nil)
}
func (c *Client) UpdateWorkCalendarEntry(ctx context.Context, team, calendar, id string, revision int64, in WorkCalendarEntryInput) (WorkCalendarEntry, error) {
	return c.entryDeclaration(ctx, http.MethodPut, team, calendar, id, revision, in)
}
func (c *Client) DeleteWorkCalendarEntry(ctx context.Context, team, calendar, id string, revision int64) error {
	return allowAbsent(c.calendarRequest(ctx, http.MethodDelete, workCalendarEntryPath(team, calendar, id), revision, nil, nil))
}
