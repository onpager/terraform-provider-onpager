package client

import (
	"errors"
	"net/http"
)

// Only these four directory creates accept a client-supplied key. In
// particular ServiceAccountInput and OIDCGroupMappingInput also serve PUTs.
func directoryHeaders(method string, input any) (http.Header, error) {
	h := make(http.Header)
	if method != http.MethodPost {
		return h, nil
	}
	var id string
	switch v := input.(type) {
	case ServiceAccountInput:
		id = v.RequestID
	case GroupInput:
		id = v.RequestID
	case OIDCGroupMappingInput:
		id = v.RequestID
	case LocalUserInput:
		id = v.RequestID
	}
	if id != "" {
		if !validResponseID(id) {
			return nil, errors.New("directory request_id must be a nonzero canonical lowercase UUID")
		}
		h.Set("Idempotency-Key", id)
	}
	return h, nil
}
