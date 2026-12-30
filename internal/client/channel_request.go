package client

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

func channelRevision(headers http.Header, revision int64) bool {
	tags := headers.Values("ETag")
	return revision > 0 && len(tags) == 1 && tags[0] == fmt.Sprintf(`"%d"`, revision)
}

// Control records a receipt for each keyed channel POST/PUT. Only these
// writes can be replayed after losing a response, using the original ETag.
func (c *Client) channelRequest(ctx context.Context, method, route string, input any, etag, key string) ([]byte, int, http.Header, error) {
	h := make(http.Header)
	write := method == http.MethodPost || method == http.MethodPut
	if write {
		if !validResponseID(key) {
			return nil, 0, nil, errors.New("channel writes require a nonzero UUID idempotency key")
		}
		h.Set("Idempotency-Key", key)
	}
	if etag != "" {
		h.Set("If-Match", etag)
	}
	var headers http.Header
	data, status, err := c.sendJSON(ctx, method, route, input, h, &headers)
	if write && err != nil && ctx.Err() == nil && (status == 0 || status >= 200 && status < 300) {
		// Keep a confirmed commit and its scoped Location if the replay
		// also fails, for example after a concurrent permission change.
		var replay http.Header
		b, code, retryErr := c.sendJSON(ctx, method, route, input, h, &replay)
		if retryErr == nil || status == 0 {
			return b, code, replay, retryErr
		}
		err = fmt.Errorf("lost channel response after HTTP %d. Replay failed: %v", status, retryErr)
	}
	return data, status, headers, err
}

// For both channel and binding creates, a scoped Location can recover a lost
// identity. Never follow it or choose between conflicting identities.
func createdChannelID(collectionPath string, body []byte, headers http.Header) string {
	var receipt Receipt
	complete := json.Unmarshal(body, &receipt) == nil && validResponseID(receipt.ID)
	locations := headers.Values("Location")
	if len(locations) > 0 {
		got, ok := strings.CutPrefix(locations[0], collectionPath+"/")
		if len(locations) != 1 || !ok || !validResponseID(got) || (receipt.ID != "" && got != receipt.ID) {
			return ""
		}
		return got
	}
	if !complete {
		return ""
	}
	return receipt.ID
}

func (c *Client) deleteChannel(ctx context.Context, route string, revision int64, verify func() error) error {
	if revision <= 0 {
		return errors.New("refresh the channel configuration before deleting it")
	}
	data, status, _, err := c.channelRequest(ctx, http.MethodDelete, route, nil, fmt.Sprintf(`"%d"`, revision), "")
	if err == nil && status == http.StatusNoContent && len(data) == 0 {
		return nil
	}
	if status >= 300 {
		return allowAbsent(err)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// A lost DELETE response permits a read, never a second write with a
	// different precondition.
	if err := verify(); err != nil {
		return allowAbsent(err)
	}
	return errors.New("the channel configuration still exists after an unconfirmed deletion. Review a new plan before retrying")
}
