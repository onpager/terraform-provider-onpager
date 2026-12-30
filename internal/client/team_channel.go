package client

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type TeamChannelScope = BotScope

type TeamChannelAddress struct {
	BotID   string           `json:"bot_id"`
	Scope   TeamChannelScope `json:"scope"`
	ChatID  string           `json:"chat_id"`
	Kind    string           `json:"kind"`
	TopicID *string          `json:"topic_id"`
}

// A PUT can omit the address to leave it untouched. Both flags and the
// nullable label always describe the complete desired configuration.
type TeamChannelInput struct {
	Alerts  bool                `json:"alerts"`
	Oncall  bool                `json:"oncall"`
	Label   *string             `json:"label"`
	Address *TeamChannelAddress `json:"address,omitempty"`
}

type TeamChannel struct {
	ID           string             `json:"id"`
	TeamID       string             `json:"team_id"`
	Revision     int64              `json:"revision"`
	Alerts       bool               `json:"alerts"`
	Oncall       bool               `json:"oncall"`
	Label        *string            `json:"label"`
	Address      TeamChannelAddress `json:"address"`
	Messenger    string             `json:"messenger"`
	BotName      string             `json:"bot_name"`
	DisplayName  string             `json:"display_name"`
	Availability string             `json:"availability"`
	Audience     string             `json:"audience"`
}

var teamChannelChatID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,255}$`)

func (in TeamChannelInput) Validate() error {
	if v := in.Label; v != nil && (*v == "" || strings.TrimSpace(*v) != *v || !utf8.ValidString(*v) ||
		utf8.RuneCountInString(*v) > 128 || strings.ContainsFunc(*v, unicode.IsControl)) {
		return errors.New("channel label must contain 1 to 128 characters without controls or surrounding whitespace")
	}
	a := in.Address
	if a == nil {
		return nil
	}
	if !validResponseID(a.BotID) {
		return errors.New("channel bot_id must be a nonzero canonical lowercase UUID")
	}
	if !validBotScope("", a.Scope.ID) {
		return errors.New("channel scope ID must contain 1 to 512 UTF-8 bytes without controls or surrounding whitespace")
	}
	if !teamChannelChatID.MatchString(a.ChatID) {
		return errors.New("channel chat_id must contain 1 to 255 ASCII letters, digits, underscores or hyphens")
	}
	switch a.Kind {
	case "chat", "broadcast", "forum_general":
		if a.TopicID != nil {
			return errors.New("only forum_topic accepts a topic_id")
		}
	case "forum_topic":
		if in.Label == nil || a.TopicID == nil {
			return errors.New("forum_topic requires a label and topic_id")
		}
		id, err := strconv.ParseInt(*a.TopicID, 10, 32)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != *a.TopicID {
			return errors.New("topic_id must be a decimal string from 1 to 2147483647 without leading zeros")
		}
	default:
		return errors.New("channel kind must be chat, broadcast, forum_general or forum_topic")
	}
	if a.messenger() == "" {
		return errors.New("channel scope kind, chat_id and destination kind are incompatible")
	}
	return nil
}

// Telegram and Pachca both use bot_account. Their shared chat IDs have
// opposite signs. Keep the original text, including full 64-bit Discord IDs.
func (a TeamChannelAddress) messenger() string {
	switch a.Scope.Kind {
	case "bot_account":
		id, err := strconv.ParseInt(a.ChatID, 10, 64)
		if err == nil && strconv.FormatInt(id, 10) == a.ChatID {
			if id < 0 {
				return "telegram"
			}
			if id > 0 && a.Kind == "chat" {
				return "pachca"
			}
		}
	case "workspace":
		if a.Kind == "chat" && len(a.ChatID) > 1 && (a.ChatID[0] == 'C' || a.ChatID[0] == 'G') {
			return "slack"
		}
	case "team":
		if a.Kind == "chat" {
			return "mattermost"
		}
	case "guild":
		id, err := strconv.ParseUint(a.ChatID, 10, 64)
		if a.Kind == "chat" && err == nil && id > 0 && strconv.FormatUint(id, 10) == a.ChatID {
			return "discord"
		}
	}
	return ""
}

func teamChannelsPath(team string) string { return teamPath(team) + "/channels" }

func decodeTeamChannel(raw []byte, headers http.Header, team, id string) (TeamChannel, error) {
	var body struct {
		TeamChannel
		BotID string `json:"bot_id"`
		Kind  string `json:"kind"`
	}
	if json.Unmarshal(raw, &body) != nil || body.ID != id || body.TeamID != team || !channelRevision(headers, body.Revision) {
		return TeamChannel{}, errors.New("OnPager returned an invalid team channel, identity or ETag")
	}
	// False, null and empty display fields are legitimate values. Control
	// deliberately hides bot details when the bot is no longer visible.
	var fields struct {
		Alerts      *bool          `json:"alerts"`
		Oncall      *bool          `json:"oncall"`
		Messenger   *string        `json:"messenger"`
		BotName     *string        `json:"bot_name"`
		DisplayName *string        `json:"display_name"`
		Label       jsontext.Value `json:"label"`
		Address     *struct {
			TopicID jsontext.Value `json:"topic_id"`
		} `json:"address"`
	}
	if json.Unmarshal(raw, &fields) != nil || fields.Address == nil {
		return TeamChannel{}, errors.New("OnPager omitted the full team channel address. Check team_channel_catalogs.read and team_channel_catalogs.register")
	}
	in := TeamChannelInput{Label: body.Label, Address: &body.Address}
	if fields.Alerts == nil || fields.Oncall == nil || fields.Label == nil || fields.Address.TopicID == nil ||
		fields.BotName == nil || fields.Messenger == nil || fields.DisplayName == nil || body.Audience == "" ||
		body.BotID != body.Address.BotID || body.Kind != body.Address.Kind || in.Validate() != nil ||
		body.Availability != "available" && body.Availability != "unavailable" ||
		body.Messenger != body.Address.messenger() && !(body.Messenger == "" && body.Availability == "unavailable" && body.BotName == "") {
		return TeamChannel{}, errors.New("OnPager returned an incomplete or inconsistent team channel")
	}
	return body.TeamChannel, nil
}

func (c *Client) GetTeamChannel(ctx context.Context, team, id string) (TeamChannel, error) {
	if !validResponseID(team) || !validResponseID(id) {
		return TeamChannel{}, errors.New("a team UUID and a channel UUID are required")
	}
	raw, status, headers, err := c.channelRequest(ctx, http.MethodGet, teamChannelsPath(team)+"/"+id, nil, "", "")
	if err != nil {
		return TeamChannel{}, err
	}
	if status != http.StatusOK {
		return TeamChannel{}, errors.New("unexpected team channel read status")
	}
	return decodeTeamChannel(raw, headers, team, id)
}

func (c *Client) DeleteTeamChannel(ctx context.Context, team, id string, revision int64) error {
	if !validResponseID(team) || !validResponseID(id) {
		return errors.New("a team UUID and a channel UUID are required")
	}
	return c.deleteChannel(ctx, teamChannelsPath(team)+"/"+id, revision, func() error {
		_, err := c.GetTeamChannel(ctx, team, id)
		return err
	})
}
