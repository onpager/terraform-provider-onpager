package client

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// ScheduleNotificationsInput replaces schedule summaries and conflict reviewers.
// The profile-local projection and delivery status are never configuration.
type ScheduleNotificationsInput struct {
	OncallChannelIDs []string `json:"oncall_channel_ids"`
	Zone             string   `json:"zone"`
	Time             string   `json:"time"`
	Tomorrow         bool     `json:"tomorrow"`
	Week             bool     `json:"week"`
	Weekday          int64    `json:"weekday"`
	GapsOnly         bool     `json:"gaps_only"`
	Coverage         string   `json:"coverage"`
	Minimum          int64    `json:"minimum"`
	ReviewerIDs      []string `json:"reviewer_ids,omitempty"`
}

type ScheduleNotifications struct {
	ScheduleNotificationsInput
	Revision  int64 `json:"revision"`
	Committed bool  `json:"-"`
}

func ValidScheduleNotificationTime(value string) bool {
	clock, err := time.Parse("15:04", value)
	return err == nil && clock.Format("15:04") == value
}

func (v ScheduleNotificationsInput) Validate() error {
	if v.OncallChannelIDs == nil || !validScheduleSelection(v.OncallChannelIDs) || !validScheduleSelection(v.ReviewerIDs) {
		return errors.New("supply oncall_channel_ids and use up to 100 distinct UUIDs per channel or reviewer set")
	}
	if (v.Tomorrow || v.Week) && len(v.OncallChannelIDs) == 0 {
		return errors.New("tomorrow or week requires at least one on-call team channel")
	}
	if err := ValidateTimezone(v.Zone); err != nil {
		return err
	}
	if !ValidScheduleNotificationTime(v.Time) {
		return errors.New("time must use the 24-hour HH:MM format")
	}
	if v.Weekday < 0 || v.Weekday > 6 || v.Minimum < 1 {
		return errors.New("weekday must be 0 through 6 and minimum must be positive")
	}
	if v.Coverage != "always" && v.Coverage != "calendar" && v.Coverage != "rotations" {
		return errors.New("coverage must be rotations, calendar or always")
	}
	return nil
}

func (v ScheduleNotificationsInput) matches(in ScheduleNotificationsInput) bool {
	return v.Zone == in.Zone && v.Time == in.Time && v.Tomorrow == in.Tomorrow &&
		v.Week == in.Week && v.Weekday == in.Weekday && v.GapsOnly == in.GapsOnly &&
		v.Coverage == in.Coverage && v.Minimum == in.Minimum &&
		sameScheduleSelection(v.OncallChannelIDs, in.OncallChannelIDs) && sameScheduleSelection(v.ReviewerIDs, in.ReviewerIDs)
}

func (c *Client) GetScheduleNotifications(ctx context.Context, team, schedule string) (ScheduleNotifications, error) {
	return c.scheduleNotificationsRequest(ctx, team, schedule, 0, nil)
}

func (c *Client) PutScheduleNotifications(ctx context.Context, team, schedule string, revision int64, input ScheduleNotificationsInput) (ScheduleNotifications, error) {
	if revision < 1 {
		return ScheduleNotifications{}, errors.New("refresh the schedule notification settings for their positive revision")
	}
	if err := input.Validate(); err != nil {
		return ScheduleNotifications{}, err
	}
	return c.scheduleNotificationsRequest(ctx, team, schedule, revision, &input)
}

func (c *Client) scheduleNotificationsRequest(ctx context.Context, team, schedule string, revision int64, input *ScheduleNotificationsInput) (ScheduleNotifications, error) {
	var out ScheduleNotifications
	path, err := teamSchedulePath(team, schedule)
	if err != nil {
		return out, err
	}
	var headers http.Header
	var body any
	method, tag := http.MethodGet, ""
	if input != nil {
		body, method, tag = input, http.MethodPut, fmt.Sprintf(`"%d"`, revision)
	}
	data, status, err := c.rawJSONRequestHeaders(ctx, method, path+"/notifications", body, tag, &headers)
	out.Committed = input != nil && status >= 200 && status < 300
	if err != nil {
		return out, err
	}

	// A no-op keeps this section's revision. A change advances it exactly once.
	var fields map[string]jsontext.Value
	var current int64
	if status != http.StatusOK || json.Unmarshal(data, &fields) != nil ||
		json.Unmarshal(fields["revision"], &current) != nil || !channelRevision(headers, current) ||
		input != nil && current != revision && current != revision+1 {
		return out, errors.New("OnPager returned an invalid schedule notification revision or ETag")
	}
	out.Revision = current
	// False and Sunday (zero) are valid. Missing and null values cannot confirm either.
	for _, key := range []string{"tomorrow", "week", "weekday", "gaps_only"} {
		if fields[key] == nil || string(fields[key]) == "null" {
			return out, errors.New("OnPager returned incomplete schedule notification settings")
		}
	}
	if string(fields["reviewer_ids"]) == "null" || json.Unmarshal(data, &out.ScheduleNotificationsInput) != nil || out.Validate() != nil {
		return out, errors.New("OnPager returned invalid schedule notification settings")
	}
	if input != nil && out.Zone != input.Zone {
		return out, errors.New("OnPager returned a different schedule notification zone after saving. Check that Control persists the configured zone independently of the request time zone")
	}
	if input != nil && !out.matches(*input) {
		return out, errors.New("OnPager did not confirm the requested schedule notification settings")
	}
	return out, nil
}
