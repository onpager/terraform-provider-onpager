package client

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"time"
)

func (c *Client) CreateTeamChannel(ctx context.Context, team, key string, in TeamChannelInput) (TeamChannel, error) {
	if in.Address == nil {
		return TeamChannel{}, errors.New("creating a team channel requires an address")
	}
	return c.saveTeamChannel(ctx, team, "", 0, key, in)
}

func (c *Client) UpdateTeamChannel(ctx context.Context, team, id string, revision int64, key string, in TeamChannelInput) (TeamChannel, error) {
	if !validResponseID(id) || revision <= 0 {
		return TeamChannel{}, errors.New("refresh the team channel before updating it")
	}
	return c.saveTeamChannel(ctx, team, id, revision, key, in)
}

// A nonempty ID on error identifies a committed channel. A failed operation
// or an unverified receipt must never authorize writes with a new revision.
func (c *Client) saveTeamChannel(ctx context.Context, team, id string, revision int64, key string, in TeamChannelInput) (TeamChannel, error) {
	if !validResponseID(team) {
		return TeamChannel{}, errors.New("a team UUID is required")
	}
	if err := in.Validate(); err != nil {
		return TeamChannel{}, err
	}
	method, route, tag, want := http.MethodPost, teamChannelsPath(team), "", http.StatusCreated
	if id != "" {
		method, route, tag, want = http.MethodPut, route+"/"+id, fmt.Sprintf(`"%d"`, revision), http.StatusOK
	}
	raw, status, headers, err := c.channelRequest(ctx, method, route, in, tag, key)
	var out TeamChannel
	switch status {
	case http.StatusAccepted:
		if err != nil {
			return TeamChannel{}, err
		}
		id, err = c.waitTeamChannel(ctx, team, id, raw, headers)
		if err != nil {
			return TeamChannel{}, err
		}
		out, err = c.GetTeamChannel(ctx, team, id)
	case want:
		if method == http.MethodPost {
			id = createdChannelID(route, raw, headers)
			var owner struct {
				TeamID string `json:"team_id"`
			}
			if id == "" || json.Unmarshal(raw, &owner) == nil && owner.TeamID != "" && owner.TeamID != team {
				return TeamChannel{}, errors.New("OnPager did not confirm the new channel identity for this team")
			}
		}
		if err == nil {
			out, err = decodeTeamChannel(raw, headers, team, id)
		}
	default:
		if err == nil {
			err = errors.New("unexpected team channel write status")
		}
		return TeamChannel{}, err
	}
	partial := TeamChannel{ID: id, TeamID: team}
	if err != nil {
		if ctx.Err() != nil {
			return partial, fmt.Errorf("team channel %s was saved but verification was interrupted: %w", id, ctx.Err())
		}
		// In particular, a 404 after success is not a failed create.
		return partial, fmt.Errorf("team channel %s was saved but could not be verified. Refresh before retrying. %v", id, err)
	}
	// Address verification always creates revision 1 or increments the
	// saved revision. Only a synchronous equivalent PUT keeps the old tag.
	noChange := status == http.StatusOK && out.Revision == revision
	if (!noChange && out.Revision != revision+1) || out.Alerts != in.Alerts || out.Oncall != in.Oncall ||
		!reflect.DeepEqual(out.Label, in.Label) || in.Address != nil && !reflect.DeepEqual(out.Address, *in.Address) {
		return partial, errors.New("the saved team channel revision or configuration differs from the requested change. Refresh and review a new plan")
	}
	return out, nil
}

type teamChannelOperation struct {
	ID          string `json:"id"`
	Status      string `json:"status"`
	ResourceID  string `json:"resource_id"`
	ResourceURL string `json:"resource_url"`
	ErrorCode   string `json:"error_code"`
	ErrorStatus int    `json:"error_status"`
}

// TeamChannelVerificationError is a terminal response from the worker.
// Replaying the same idempotency key would only return that failed operation.
type TeamChannelVerificationError struct {
	OperationID string
	StatusCode  int
	Code        string
}

func (e *TeamChannelVerificationError) Error() string {
	return fmt.Sprintf("channel operation %s failed with HTTP %d (%s)", e.OperationID, e.StatusCode, e.Code)
}

func (o teamChannelOperation) pending() bool {
	return o.Status == "pending" && o.ResourceID == "" && o.ResourceURL == "" && o.ErrorCode == "" && o.ErrorStatus == 0
}

func (c *Client) waitTeamChannel(ctx context.Context, team, expectedID string, raw []byte, headers http.Header) (string, error) {
	var receipt teamChannelOperation
	if json.Unmarshal(raw, &receipt) != nil || !validResponseID(receipt.ID) || !receipt.pending() {
		return "", errors.New("OnPager returned an invalid channel verification receipt")
	}
	// Derive both URLs locally. Server links only corroborate the scoped
	// identities and must never redirect a bearer token elsewhere.
	route := teamPath(team) + "/channel-operations/" + receipt.ID
	if locations := headers.Values("Location"); len(locations) != 1 || locations[0] != route {
		return "", errors.New("OnPager returned an unexpected channel verification location")
	}
	// Control expires pending operations after five minutes. Allow a final
	// request for the expiry result while honoring an earlier caller deadline.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute+c.http.Timeout)
	defer cancel()
	for {
		if err := waitTeamChannelRetry(ctx, headers); err != nil {
			return "", fmt.Errorf("waiting for channel operation %s: %w", receipt.ID, err)
		}
		var status int
		var err error
		raw, status, headers, err = c.channelRequest(ctx, http.MethodGet, route, nil, "", "")
		if err != nil {
			if ctx.Err() != nil {
				return "", fmt.Errorf("checking channel operation %s: %w", receipt.ID, ctx.Err())
			}
			// A missing operation does not imply a missing channel.
			return "", fmt.Errorf("could not check channel operation %s: %v", receipt.ID, err)
		}
		var op teamChannelOperation
		if status != http.StatusOK || json.Unmarshal(raw, &op) != nil || op.ID != receipt.ID {
			return "", fmt.Errorf("OnPager returned an invalid response for channel operation %s", receipt.ID)
		}
		switch {
		case op.pending():
			continue
		case op.Status == "failed" && op.ResourceID == "" && op.ResourceURL == "" &&
			op.ErrorStatus >= 400 && op.ErrorStatus < 600 && safeCode.MatchString(op.ErrorCode):
			return "", &TeamChannelVerificationError{OperationID: op.ID, StatusCode: op.ErrorStatus, Code: op.ErrorCode}
		case op.Status == "succeeded" && op.ErrorCode == "" && op.ErrorStatus == 0 &&
			validResponseID(op.ResourceID) && (expectedID == "" || op.ResourceID == expectedID) &&
			op.ResourceURL == teamChannelsPath(team)+"/"+op.ResourceID:
			return op.ResourceID, nil
		default:
			return "", fmt.Errorf("OnPager returned an inconsistent result for channel operation %s", receipt.ID)
		}
	}
}

func waitTeamChannelRetry(ctx context.Context, headers http.Header) error {
	delay := 2 * time.Second
	if values := headers.Values("Retry-After"); len(values) != 0 {
		seconds, err := strconv.ParseUint(values[0], 10, 32)
		if len(values) != 1 || err != nil {
			return errors.New("invalid Retry-After for channel verification")
		}
		delay = time.Duration(seconds) * time.Second
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(delay):
		return ctx.Err()
	}
}
