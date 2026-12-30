package client

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
)

// ServiceAlertChannel is a single service binding. Display and availability
// fields describe the underlying channel and are outside the binding's state.
type ServiceAlertChannel struct {
	ID            string `json:"id"`
	TeamChannelID string `json:"team_channel_id"`
	Revision      int64  `json:"revision"`
}

func serviceAlertChannelsPath(serviceID string) string {
	return servicePath(serviceID) + "/alert-channels"
}

func (c *Client) GetServiceAlertChannel(ctx context.Context, serviceID, id string) (ServiceAlertChannel, error) {
	if !validResponseID(serviceID) || !validResponseID(id) {
		return ServiceAlertChannel{}, errors.New("a service UUID and a binding UUID are required")
	}
	data, status, headers, err := c.channelRequest(ctx, http.MethodGet, serviceAlertChannelsPath(serviceID)+"/"+id, nil, "", "")
	if err != nil {
		return ServiceAlertChannel{}, err
	}
	var v ServiceAlertChannel
	if status != http.StatusOK || json.Unmarshal(data, &v) != nil || v.ID != id ||
		!validResponseID(v.TeamChannelID) || !channelRevision(headers, v.Revision) {
		return ServiceAlertChannel{}, errors.New("OnPager returned an invalid service channel binding or ETag")
	}
	return v, nil
}

func (c *Client) CreateServiceAlertChannel(ctx context.Context, serviceID, teamChannelID, key string) (ServiceAlertChannel, error) {
	return c.saveServiceAlertChannel(ctx, serviceID, "", teamChannelID, 0, key)
}

func (c *Client) UpdateServiceAlertChannel(ctx context.Context, serviceID, id, teamChannelID string, revision int64, key string) (ServiceAlertChannel, error) {
	if !validResponseID(id) || revision <= 0 {
		return ServiceAlertChannel{}, errors.New("refresh the service channel binding before updating it")
	}
	return c.saveServiceAlertChannel(ctx, serviceID, id, teamChannelID, revision, key)
}

func (c *Client) saveServiceAlertChannel(ctx context.Context, serviceID, id, teamChannelID string, revision int64, key string) (ServiceAlertChannel, error) {
	if !validResponseID(serviceID) || !validResponseID(teamChannelID) {
		return ServiceAlertChannel{}, errors.New("a service UUID and a team channel UUID are required")
	}
	method, route, tag, want := http.MethodPost, serviceAlertChannelsPath(serviceID), "", http.StatusCreated
	if id != "" {
		method, route, tag, want = http.MethodPut, route+"/"+id, fmt.Sprintf(`"%d"`, revision), http.StatusOK
	}
	input := map[string]string{"team_channel_id": teamChannelID}
	data, status, headers, err := c.channelRequest(ctx, method, route, input, tag, key)
	if status != want {
		if err != nil {
			return ServiceAlertChannel{}, err
		}
		return ServiceAlertChannel{}, errors.New("unexpected service channel binding response status")
	}

	// A committed write can have an incomplete receipt. Keep the known UUID
	// but never grant a future write a revision from an unverified response.
	if method == http.MethodPost {
		id = createdChannelID(route, data, headers)
		if id == "" {
			return ServiceAlertChannel{}, errors.New("OnPager did not confirm the new service channel binding identity")
		}
	}
	partial := ServiceAlertChannel{ID: id, TeamChannelID: teamChannelID}
	if err != nil {
		return partial, err
	}
	var v ServiceAlertChannel
	decoded := json.Unmarshal(data, &v) == nil
	if method == http.MethodPost && validResponseID(v.TeamChannelID) && v.TeamChannelID != teamChannelID {
		return ServiceAlertChannel{}, errors.New("OnPager returned a binding for a different team channel")
	}
	// PUT either keeps the revision for an equivalent selection or increments
	// it once. A later revision cannot confirm this write.
	unexpectedRevision := method == http.MethodPut && v.Revision != revision && v.Revision != revision+1
	if !decoded || v.ID != id || v.TeamChannelID != teamChannelID || unexpectedRevision || !channelRevision(headers, v.Revision) {
		return partial, errors.New("invalid service channel binding receipt or ETag. Refresh the binding before retrying")
	}
	return v, nil
}

func (c *Client) DeleteServiceAlertChannel(ctx context.Context, serviceID, id string, revision int64) error {
	if !validResponseID(serviceID) || !validResponseID(id) {
		return errors.New("a service UUID and a binding UUID are required")
	}
	route := serviceAlertChannelsPath(serviceID) + "/" + id
	return c.deleteChannel(ctx, route, revision, func() error {
		_, err := c.GetServiceAlertChannel(ctx, serviceID, id)
		return err
	})
}
