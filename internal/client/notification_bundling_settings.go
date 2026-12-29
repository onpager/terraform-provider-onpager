package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
)

const notificationBundlingPath = "/v1/settings/notification-bundling"

type NotificationBundlingSettings struct {
	Enabled            bool  `json:"enabled"`
	BotThreshold       int64 `json:"bot_threshold"`
	BotWindowSeconds   int64 `json:"bot_window_seconds"`
	VoiceWindowSeconds int64 `json:"voice_window_seconds"`
	BotRepeatSeconds   int64 `json:"bot_repeat_seconds"`
	VoiceRepeatSeconds int64 `json:"voice_repeat_seconds"`
	MaxRows            int64 `json:"max_rows"`
}

type NotificationBundlingSettingsPatch struct {
	Enabled            *bool  `json:"enabled,omitempty"`
	BotThreshold       *int64 `json:"bot_threshold,omitempty"`
	BotWindowSeconds   *int64 `json:"bot_window_seconds,omitempty"`
	VoiceWindowSeconds *int64 `json:"voice_window_seconds,omitempty"`
	BotRepeatSeconds   *int64 `json:"bot_repeat_seconds,omitempty"`
	VoiceRepeatSeconds *int64 `json:"voice_repeat_seconds,omitempty"`
	MaxRows            *int64 `json:"max_rows,omitempty"`
}

func (p NotificationBundlingSettingsPatch) Validate() error {
	outside := func(n *int64, min, max int64) bool {
		return n != nil && (*n < min || *n > max)
	}
	switch {
	case outside(p.BotThreshold, 3, 100):
		return errors.New("bot_threshold must be between 3 and 100")
	case outside(p.BotWindowSeconds, 1, 3600):
		return errors.New("bot_window_seconds must be between 1 and 3600")
	case outside(p.VoiceWindowSeconds, 1, 3600):
		return errors.New("voice_window_seconds must be between 1 and 3600")
	case outside(p.BotRepeatSeconds, 1, 86400) || p.BotRepeatSeconds != nil && p.BotWindowSeconds != nil && *p.BotRepeatSeconds < *p.BotWindowSeconds:
		return errors.New("bot_repeat_seconds must be between 1 and 86400 and at least bot_window_seconds")
	case outside(p.VoiceRepeatSeconds, 1, 86400) || p.VoiceRepeatSeconds != nil && p.VoiceWindowSeconds != nil && *p.VoiceRepeatSeconds < *p.VoiceWindowSeconds:
		return errors.New("voice_repeat_seconds must be between 1 and 86400 and at least voice_window_seconds")
	case outside(p.MaxRows, 1, 10):
		return errors.New("max_rows must be between 1 and 10")
	}
	return nil
}

func (p NotificationBundlingSettingsPatch) Merge(v NotificationBundlingSettings) NotificationBundlingSettings {
	if p.Enabled != nil {
		v.Enabled = *p.Enabled
	}
	if p.BotThreshold != nil {
		v.BotThreshold = *p.BotThreshold
	}
	if p.BotWindowSeconds != nil {
		v.BotWindowSeconds = *p.BotWindowSeconds
	}
	if p.VoiceWindowSeconds != nil {
		v.VoiceWindowSeconds = *p.VoiceWindowSeconds
	}
	if p.BotRepeatSeconds != nil {
		v.BotRepeatSeconds = *p.BotRepeatSeconds
	}
	if p.VoiceRepeatSeconds != nil {
		v.VoiceRepeatSeconds = *p.VoiceRepeatSeconds
	}
	if p.MaxRows != nil {
		v.MaxRows = *p.MaxRows
	}
	return v
}

func decodeNotificationBundlingSettings(raw []byte, status int) (NotificationBundlingSettings, error) {
	// A missing enabled flag cannot establish that the tenant is safe to adopt.
	var fields NotificationBundlingSettingsPatch
	if status != http.StatusOK || json.Unmarshal(raw, &fields) != nil ||
		fields.Enabled == nil || fields.BotThreshold == nil || fields.BotWindowSeconds == nil ||
		fields.VoiceWindowSeconds == nil || fields.BotRepeatSeconds == nil ||
		fields.VoiceRepeatSeconds == nil || fields.MaxRows == nil || fields.Validate() != nil {
		return NotificationBundlingSettings{}, errors.New("OnPager returned incomplete or invalid notification bundling settings")
	}
	return fields.Merge(NotificationBundlingSettings{}), nil
}

func (c *Client) GetNotificationBundlingSettings(ctx context.Context) (NotificationBundlingSettings, error) {
	data, status, err := c.unversionedJSONRequest(ctx, http.MethodGet, notificationBundlingPath, nil)
	if err != nil {
		return NotificationBundlingSettings{}, err
	}
	return decodeNotificationBundlingSettings(data, status)
}

// The boolean preserves a committed write even when the response cannot be decoded.
func (c *Client) PatchNotificationBundlingSettings(ctx context.Context, patch NotificationBundlingSettingsPatch) (NotificationBundlingSettings, bool, error) {
	if err := patch.Validate(); err != nil {
		return NotificationBundlingSettings{}, false, err
	}
	data, status, err := c.unversionedJSONRequest(ctx, http.MethodPatch, notificationBundlingPath, patch)
	committed := status >= 200 && status < 300
	if err != nil {
		return NotificationBundlingSettings{}, committed, err
	}
	saved, err := decodeNotificationBundlingSettings(data, status)
	if err == nil && patch.Merge(saved) != saved {
		return saved, committed, errors.New("OnPager did not confirm the requested notification bundling changes")
	}
	return saved, committed, err
}
