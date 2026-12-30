package client

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"slices"
)

// ScheduleHandover owns a schedule's independent handover policy revision.
// Revision zero on GET means no policy has ever been stored.
type ScheduleHandover struct {
	Enabled          bool     `json:"enabled"`
	OncallChannelIDs []string `json:"oncall_channel_ids"`
	Revision         int64    `json:"revision"`
	Committed        bool     `json:"-"`
}

func teamSchedulePath(team, schedule string) (string, error) {
	if !validResponseID(team) || !validResponseID(schedule) {
		return "", errors.New("schedule settings require nonzero canonical lowercase team and schedule UUIDs")
	}
	return teamPath(team) + "/schedules/" + schedule, nil
}

func validHandover(v ScheduleHandover) bool {
	return v.Revision >= 0 && (!v.Enabled || len(v.OncallChannelIDs) != 0) && validScheduleSelection(v.OncallChannelIDs)
}

func validScheduleSelection(ids []string) bool {
	if len(ids) > 100 {
		return false
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if !validResponseID(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func (c *Client) handoverRequest(ctx context.Context, method, team, schedule string, input *ScheduleHandover) (ScheduleHandover, error) {
	var out ScheduleHandover
	path, err := teamSchedulePath(team, schedule)
	if err != nil {
		return out, err
	}
	var body any
	if input != nil {
		if !validHandover(*input) {
			return out, errors.New("invalid handover settings or expected revision")
		}
		payload := *input
		if payload.OncallChannelIDs == nil {
			payload.OncallChannelIDs = []string{}
		}
		body = payload
	}
	raw, status, err := c.unversionedJSONRequest(ctx, method, path+"/handover", body)
	out.Committed = method == http.MethodPut && status >= 200 && status < 300
	if err != nil {
		return out, err
	}
	if status != http.StatusOK {
		return out, errors.New("OnPager returned an unexpected handover response status")
	}
	var wire struct {
		Enabled          *bool     `json:"enabled"`
		OncallChannelIDs *[]string `json:"oncall_channel_ids"`
		Revision         *int64    `json:"revision"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return out, errors.New("OnPager returned invalid handover settings")
	}
	if wire.Revision != nil && *wire.Revision >= 0 && (input == nil || *wire.Revision == input.Revision || *wire.Revision == input.Revision+1) {
		out.Revision = *wire.Revision
	}
	if wire.Enabled == nil || wire.OncallChannelIDs == nil || wire.Revision == nil {
		return out, errors.New("OnPager returned incomplete handover settings")
	}
	out.Enabled, out.OncallChannelIDs = *wire.Enabled, *wire.OncallChannelIDs
	if *wire.Revision < 0 || !validHandover(out) || method == http.MethodGet && out.Revision == 0 && (out.Enabled || len(out.OncallChannelIDs) > 0) {
		return out, errors.New("OnPager returned invalid handover settings")
	}
	if input != nil && (out.Revision < 1 || out.Enabled != input.Enabled || !sameScheduleSelection(input.OncallChannelIDs, out.OncallChannelIDs)) {
		return out, errors.New("OnPager did not confirm the requested handover settings")
	}
	return out, nil
}

func sameScheduleSelection(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

func (c *Client) GetScheduleHandover(ctx context.Context, team, schedule string) (ScheduleHandover, error) {
	return c.handoverRequest(ctx, http.MethodGet, team, schedule, nil)
}
func (c *Client) PutScheduleHandover(ctx context.Context, team, schedule string, input ScheduleHandover) (ScheduleHandover, error) {
	return c.handoverRequest(ctx, http.MethodPut, team, schedule, &input)
}
