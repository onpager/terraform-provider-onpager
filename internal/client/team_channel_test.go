package client_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onpager/terraform-provider-onpager/internal/client"
)

const (
	tcBot         = "33333333-3333-4333-8333-333333333333"
	tcID          = "44444444-4444-4444-8444-444444444444"
	tcKey         = "55555555-5555-4555-8555-555555555555"
	tcOp          = "66666666-6666-4666-8666-666666666666"
	tcPath        = "/v1/teams/" + teamID + "/channels"
	tcEntry       = tcPath + "/" + tcID
	tcOperation   = "/v1/teams/" + teamID + "/channel-operations/" + tcOp
	tcAddressJSON = `{"bot_id":"` + tcBot + `","scope":{"kind":"bot_account","id":"123"},"chat_id":"-100123","kind":"chat","topic_id":null}`
	tcJSON        = `{"id":"` + tcID + `","team_id":"` + teamID + `","bot_id":"` + tcBot + `","revision":1,"display_name":"Room","bot_name":"Relay","messenger":"telegram","alerts":false,"oncall":false,"label":null,"availability":"unavailable","audience":"private","kind":"chat","usage":{"services":0,"schedules":0,"hidden":false,"oncall_blocked":false},"address":` + tcAddressJSON + `}`
	tcPending     = `{"id":"` + tcOp + `","status":"pending"}`
	tcSuccess     = `{"id":"` + tcOp + `","status":"succeeded","resource_id":"` + tcID + `","resource_url":"` + tcEntry + `"}`
)

func tcInput() client.TeamChannelInput {
	return client.TeamChannelInput{Address: &client.TeamChannelAddress{
		BotID: tcBot, Scope: client.TeamChannelScope{Kind: "bot_account", ID: "123"},
		Kind: "chat", ChatID: "-100123",
	}}
}

func tcPayloadMatches(body []byte, payload string) bool {
	var got, want map[string]any
	return json.Unmarshal(body, &got) == nil && json.Unmarshal([]byte(payload), &want) == nil && reflect.DeepEqual(got, want)
}

func TestTeamChannelUnsafeRequests(t *testing.T) {
	c := fixtureClient(t, func(http.ResponseWriter, *http.Request) {
		t.Error("unsafe request reached Control")
	})
	ctx := t.Context()
	_, owner := c.GetTeamChannel(ctx, "../team", tcID)
	_, id := c.GetTeamChannel(ctx, teamID, "")
	_, create := c.CreateTeamChannel(ctx, teamID, tcKey, client.TeamChannelInput{})
	_, team := c.CreateTeamChannel(ctx, "../team", tcKey, tcInput())
	_, key := c.CreateTeamChannel(ctx, teamID, "invalid", tcInput())
	_, empty := c.UpdateTeamChannel(ctx, teamID, "", 1, tcKey, tcInput())
	_, version := c.UpdateTeamChannel(ctx, teamID, tcID, 0, tcKey, tcInput())
	if owner == nil || id == nil || create == nil || team == nil || key == nil || empty == nil || version == nil ||
		c.DeleteTeamChannel(ctx, teamID, "", 1) == nil || c.DeleteTeamChannel(ctx, teamID, tcID, 0) == nil {
		t.Error("invalid channel request was accepted")
	}
}

func TestTeamChannelSynchronousWrite(t *testing.T) {
	updated := strings.NewReplacer(`"revision":1`, `"revision":2`, `"alerts":false`, `"alerts":true`, `"label":null`, `"label":"Explicit"`).Replace(tcJSON)
	for _, tt := range []struct {
		name                string
		status              int
		tag, location, body string
		wantID              string
		wantRevision        int64
	}{
		{"created", 201, `"1"`, tcEntry, tcJSON, tcID, 1},
		{"partial created", 201, "", tcEntry, "{", tcID, 0},
		{"foreign location", 201, `"1"`, "https://example.invalid" + tcEntry, tcJSON, "", 0},
		{"foreign team", 201, `"1"`, tcEntry, strings.Replace(tcJSON, teamID, serviceID, 1), "", 0},
		{"flag and label", 200, `"2"`, "", updated, tcID, 2},
		{"equivalent", 200, `"1"`, "", tcJSON, tcID, 1},
		{"wrong label", 200, `"2"`, "", strings.Replace(updated, `"Explicit"`, `"Room"`, 1), tcID, 0},
		{"wrong flags", 200, `"2"`, "", strings.Replace(updated, `"alerts":true`, `"alerts":false`, 1), tcID, 0},
		{"wrong tag", 200, `"9"`, "", updated, tcID, 0},
		{"wrong revision", 200, `"9"`, "", strings.Replace(updated, `"revision":2`, `"revision":9`, 1), tcID, 0},
		{"refused", 403, "", "", "", "", 0},
		{"stale", 412, "", "", "", "", 0},
		{"in use", 409, "", "", "", "", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			in := tcInput()
			method, route, match := "POST", tcPath, ""
			payload := `{"alerts":false,"oncall":false,"label":null,"address":` + tcAddressJSON + `}`
			if tt.status != 201 {
				method, route, match = "PUT", tcEntry, `"1"`
				if tt.name != "equivalent" {
					in = client.TeamChannelInput{Alerts: true, Label: new("Explicit")}
					payload = `{"alerts":true,"oncall":false,"label":"Explicit"}`
				}
			}
			var calls atomic.Int32
			c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
				data, _ := io.ReadAll(r.Body)
				if calls.Add(1) != 1 || r.Method != method || r.URL.RequestURI() != route ||
					r.Header.Get("If-Match") != match || r.Header.Get("Idempotency-Key") != tcKey || !tcPayloadMatches(data, payload) {
					t.Error("incorrect request body, key or revision")
				}
				if tt.location != "" {
					w.Header().Set("Location", tt.location)
				}
				w.Header().Set("ETag", tt.tag)
				w.WriteHeader(tt.status)
				io.WriteString(w, tt.body)
			})
			var v client.TeamChannel
			var err error
			if method == "POST" {
				v, err = c.CreateTeamChannel(t.Context(), teamID, tcKey, in)
			} else {
				v, err = c.UpdateTeamChannel(t.Context(), teamID, tcID, 1, tcKey, in)
			}
			if (err == nil) != (tt.wantRevision > 0) || v.ID != tt.wantID || v.Revision != tt.wantRevision || calls.Load() != 1 {
				t.Fatalf("got ID %q revision %d with error %v", v.ID, v.Revision, err)
			}
		})
	}
}

func tcAccepted(w http.ResponseWriter, retry string) {
	w.Header().Set("Location", tcOperation)
	w.Header().Set("Retry-After", retry)
	w.WriteHeader(202)
	io.WriteString(w, tcPending)
}

func TestTeamChannelAsyncWrite(t *testing.T) {
	for _, method := range []string{"POST", "PUT"} {
		t.Run(method, func(t *testing.T) {
			route, match, revision := tcPath, "", int64(1)
			if method == "PUT" {
				route, match, revision = tcEntry, `"1"`, 2
			}
			in := tcInput()
			in.Address.Kind, in.Address.TopicID, in.Label, in.Oncall = "forum_topic", new("42"), new("Topic"), true
			addr := strings.NewReplacer(`"chat"`, `"forum_topic"`, `"topic_id":null`, `"topic_id":"42"`).Replace(tcAddressJSON)
			payload := `{"alerts":false,"oncall":true,"label":"Topic","address":` + addr + `}`
			entry := strings.NewReplacer(`"revision":1`, fmt.Sprintf(`"revision":%d`, revision), `"label":null`, `"label":"Topic"`, `"oncall":false`, `"oncall":true`, `"chat"`, `"forum_topic"`, tcAddressJSON, addr).Replace(tcJSON)
			var calls atomic.Int32
			c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
				call := calls.Add(1)
				data, _ := io.ReadAll(r.Body)
				if r.Header.Get("Authorization") != "Bearer fixture-token" {
					t.Error("lost principal")
				}
				if call <= 2 {
					if r.Method != method || r.URL.RequestURI() != route ||
						r.Header.Get("If-Match") != match || r.Header.Get("Idempotency-Key") != tcKey || !tcPayloadMatches(data, payload) {
						t.Error("wrong async request or replay")
					}
					if call == 1 {
						panic(http.ErrAbortHandler)
					}
					tcAccepted(w, "0")
					return
				}
				if r.Method != "GET" || r.Header.Get("Idempotency-Key") != "" || r.Header.Get("If-Match") != "" || len(data) != 0 {
					t.Error("poll and refresh must be read only")
				}
				switch {
				case call == 3 && r.URL.RequestURI() == tcOperation:
					w.Header().Set("Retry-After", "0")
					io.WriteString(w, tcPending)
				case call == 4 && r.URL.RequestURI() == tcOperation:
					io.WriteString(w, tcSuccess)
				case call == 5 && r.URL.RequestURI() == tcEntry:
					w.Header().Set("ETag", fmt.Sprintf(`"%d"`, revision))
					io.WriteString(w, entry)
				default:
					t.Error("unexpected request during verification")
				}
			})
			var v client.TeamChannel
			var err error
			if method == "POST" {
				v, err = c.CreateTeamChannel(t.Context(), teamID, tcKey, in)
			} else {
				v, err = c.UpdateTeamChannel(t.Context(), teamID, tcID, 1, tcKey, in)
			}
			if err != nil || calls.Load() != 5 || v.ID != tcID || v.Revision != revision || v.Label == nil || *v.Label != "Topic" || v.DisplayName != "Room" || v.Address.TopicID == nil || *v.Address.TopicID != "42" {
				t.Fatalf("async write: %d calls, error %v", calls.Load(), err)
			}
		})
	}
}

func TestTeamChannelPollCancellation(t *testing.T) {
	var calls atomic.Int32
	c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) > 1 {
			t.Error("ignored Retry-After")
		}
		tcAccepted(w, "60")
	})
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	got, err := c.CreateTeamChannel(ctx, teamID, tcKey, tcInput())
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), tcOp) || got.ID != "" || calls.Load() != 1 {
		t.Fatalf("poll cancellation: %d calls, error %v", calls.Load(), err)
	}
}

func TestTeamChannelRejectsUnsafeVerification(t *testing.T) {
	for _, tt := range []struct {
		name, location, retry, receipt, result string
		status                                 int
		want                                   string
	}{
		{"foreign origin", "https://example.invalid" + tcOperation, "0", tcPending, "", 0, ""},
		{"wrong team", strings.Replace(tcOperation, teamID, serviceID, 1), "0", tcPending, "", 0, ""},
		{"query", tcOperation + "?secret", "0", tcPending, "", 0, ""},
		{"wrong operation", tcOperation, "0", strings.Replace(tcPending, tcOp, tcID, 1), "", 0, ""},
		{"retry overflow", tcOperation, "18446744073709551615", tcPending, "", 0, ""},
		{"missing poll", tcOperation, "0", tcPending, `{"error":{"code":"not_found"}}`, 404, tcOp},
		{"wrong poll", tcOperation, "0", tcPending, strings.Replace(tcSuccess, tcOp, tcID, 1), 200, ""},
		{"unexpected state", tcOperation, "0", tcPending, strings.Replace(tcPending, "pending", "ready", 1), 200, ""},
		{"foreign origin result", tcOperation, "0", tcPending, strings.Replace(tcSuccess, tcEntry, "https://example.invalid"+tcEntry, 1), 200, ""},
		{"wrong resource", tcOperation, "0", tcPending, strings.Replace(tcSuccess, tcID, serviceID, 1), 200, ""},
		{"foreign PUT result", tcOperation, "0", tcPending, strings.ReplaceAll(tcSuccess, tcID, serviceID), 200, ""},
		{"denied", tcOperation, "0", tcPending, `{"id":"` + tcOp + `","status":"failed","error_code":"forbidden","error_status":403}`, 200, "forbidden"},
		{"expired", tcOperation, "0", tcPending, `{"id":"` + tcOp + `","status":"failed","error_code":"expired","error_status":410}`, 200, "410"},
		{"unsafe details", tcOperation, "0", tcPending, `{"id":"` + tcOp + `","status":"failed","error_code":"token=secret","error_status":503}`, 200, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					w.Header().Set("Location", tt.location)
					w.Header().Set("Retry-After", tt.retry)
					w.WriteHeader(202)
					io.WriteString(w, tt.receipt)
					return
				}
				if tt.status == 0 || calls.Load() > 2 || r.Method != "GET" || r.URL.RequestURI() != tcOperation {
					t.Error("followed an unsafe verification URL")
					return
				}
				w.WriteHeader(tt.status)
				io.WriteString(w, tt.result)
			})
			v, err := c.UpdateTeamChannel(t.Context(), teamID, tcID, 1, tcKey, tcInput())
			if err == nil || !strings.Contains(err.Error(), tt.want) || strings.Contains(err.Error(), "secret") || client.IsNotFound(err) || v.ID != "" || (calls.Load() == 2) != (tt.status > 0) {
				t.Fatalf("unexpected verification outcome: %d calls, error %v", calls.Load(), err)
			}
			var failed *client.TeamChannelVerificationError
			confirmed := errors.As(err, &failed)
			if confirmed != (tt.name == "denied" || tt.name == "expired") || confirmed && failed.OperationID != tcOp {
				t.Fatal("terminal verification failure confused with an unknown outcome")
			}
		})
	}
}

func TestTeamChannelCancellationAfterCommit(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.RequestURI() {
		case tcPath:
			tcAccepted(w, "0")
		case tcOperation:
			io.WriteString(w, tcSuccess)
		case tcEntry:
			cancel()
			<-r.Context().Done()
		default:
			t.Error("unexpected route")
		}
	})
	v, err := c.CreateTeamChannel(ctx, teamID, tcKey, tcInput())
	if !errors.Is(err, context.Canceled) || v.ID != tcID || v.TeamID != teamID || v.Revision != 0 {
		t.Fatalf("expected committed identity with cancellation, got %q and error %v", v.ID, err)
	}
}

func TestTeamChannelAsyncCommittedIdentity(t *testing.T) {
	for _, tt := range []struct {
		name, tag, body string
		status          int
	}{
		{"read denied", "", `{"error":{"code":"forbidden"}}`, 403},
		{"gone after commit", "", `{"error":{"code":"not_found"}}`, 404},
		{"malformed", `"1"`, "{", 200},
		{"different address", `"1"`, strings.Replace(tcJSON, "-100123", "-100345", 1), 200},
		{"newer revision", `"2"`, strings.Replace(tcJSON, `"revision":1`, `"revision":2`, 1), 200},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.RequestURI() {
				case tcPath:
					tcAccepted(w, "0")
				case tcOperation:
					io.WriteString(w, tcSuccess)
				case tcEntry:
					w.Header().Set("ETag", tt.tag)
					w.WriteHeader(tt.status)
					io.WriteString(w, tt.body)
				default:
					t.Error("unexpected route")
				}
			})
			v, err := c.CreateTeamChannel(t.Context(), teamID, tcKey, tcInput())
			if err == nil || v.ID != tcID || v.TeamID != teamID || v.Revision != 0 || v.Address.BotID != "" || client.IsNotFound(err) {
				t.Fatalf("failed to isolate the committed identity, ID=%q revision=%d err=%v", v.ID, v.Revision, err)
			}
		})
	}
}

func TestTeamChannelDirectRead(t *testing.T) {
	hidden := strings.NewReplacer(`"Room"`, `""`, `"Relay"`, `""`, `"telegram"`, `""`).Replace(tcJSON)
	for _, tt := range []struct {
		name, body, tag string
		status          int
		ok, absent      bool
	}{
		{"unavailable", tcJSON, `"1"`, 200, true, false},
		{"hidden bot", hidden, `"1"`, 200, true, false},
		{"foreign team", strings.Replace(tcJSON, teamID, serviceID, 1), `"1"`, 200, false, false},
		{"foreign ID", strings.Replace(tcJSON, tcID, serviceID, 1), `"1"`, 200, false, false},
		{"inconsistent bot", strings.Replace(tcJSON, tcBot, serviceID, 1), `"1"`, 200, false, false},
		{"wrong kind", strings.Replace(tcJSON, `"chat"`, `"forum_general"`, 1), `"1"`, 200, false, false},
		{"selector only", strings.Replace(tcJSON, `,"address":`+tcAddressJSON, "", 1), `"1"`, 200, false, false},
		{"missing nullable", strings.Replace(tcJSON, `"label":null,`, "", 1), `"1"`, 200, false, false},
		{"missing topic", strings.Replace(tcJSON, `,"topic_id":null`, "", 1), `"1"`, 200, false, false},
		{"null flag", strings.Replace(tcJSON, `"oncall":false`, `"oncall":null`, 1), `"1"`, 200, false, false},
		{"missing flag", strings.Replace(tcJSON, `"alerts":false,`, "", 1), `"1"`, 200, false, false},
		{"ambiguous label", strings.Replace(tcJSON, `"label":null`, `"label":"x","label":null`, 1), `"1"`, 200, false, false},
		{"wrong status", tcJSON, `"1"`, 202, false, false},
		{"wrong tag", tcJSON, `"2"`, 200, false, false},
		{"weak tag", tcJSON, `W/"1"`, 200, false, false},
		{"unauthorized", `{"error":{"code":"forbidden","message":"secret"}}`, "", 403, false, false},
		{"not found", `{"error":{"code":"not_found"}}`, "", 404, false, true},
		{"missing route", "", "", 404, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.RequestURI() != tcEntry || r.Header.Get("Idempotency-Key") != "" || r.Header.Get("If-Match") != "" {
					t.Error("expected a direct channel GET")
				}
				w.Header().Set("ETag", tt.tag)
				w.WriteHeader(tt.status)
				io.WriteString(w, tt.body)
			})
			v, err := c.GetTeamChannel(t.Context(), teamID, tcID)
			if (err == nil) != tt.ok || client.IsNotFound(err) != tt.absent || err != nil && (v.ID != "" || strings.Contains(err.Error(), "secret")) {
				t.Fatalf("read returned ID %q and error %v", v.ID, err)
			}
			if tt.ok && (v.ID != tcID || v.TeamID != teamID || v.Revision != 1 || v.Address.ChatID != "-100123" || v.Label != nil || v.Alerts || v.Oncall || v.Availability != "unavailable" || v.Audience != "private") {
				t.Fatal("incomplete channel state")
			}
		})
	}
}

func TestTeamChannelDelete(t *testing.T) {
	for _, tt := range []struct {
		status  int
		check   int
		removed bool
	}{
		{204, 0, true}, {404, 0, true}, {409, 0, false}, {412, 0, false}, {403, 0, false},
		{0, 404, true}, {0, 403, false}, {0, 200, false},
	} {
		t.Run(fmt.Sprint(tt), func(t *testing.T) {
			var calls atomic.Int32
			c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if len(body) != 0 || r.URL.RequestURI() != tcEntry || r.Header.Get("Idempotency-Key") != "" {
					t.Error("unexpected request during deletion")
				}
				status := tt.status
				if calls.Add(1) == 1 {
					if r.Method != "DELETE" || r.Header.Get("If-Match") != `"1"` {
						t.Error("missing channel deletion precondition")
					}
					if status == 0 {
						panic(http.ErrAbortHandler)
					}
				} else {
					if r.Method != "GET" || r.Header.Get("If-Match") != "" || tt.check == 0 {
						t.Error("only a GET can verify an uncertain delete")
						return
					}
					status = tt.check
				}
				w.Header().Set("ETag", `"1"`)
				w.WriteHeader(status)
				switch status {
				case 404:
					io.WriteString(w, `{"error":{"code":"not_found"}}`)
				case 200:
					io.WriteString(w, tcJSON)
				}
			})
			err := c.DeleteTeamChannel(t.Context(), teamID, tcID, 1)
			if (err == nil) != tt.removed || (calls.Load() == 2) != (tt.check != 0) {
				t.Errorf("delete verification: %d calls, error %v", calls.Load(), err)
			}
		})
	}
}

func TestTeamChannelInput(t *testing.T) {
	for _, tc := range []struct {
		scope, chat, kind string
		topic, label      *string
		invalid           bool
	}{
		{"bot_account", "-100", "broadcast", nil, nil, false},
		{"bot_account", "-100", "forum_general", nil, nil, false},
		{"bot_account", "-100", "forum_topic", new("2147483647"), new(strings.Repeat("Б", 128)), false},
		{"bot_account", "9223372036854775807", "chat", nil, nil, false},
		{"workspace", "G123", "chat", nil, nil, false},
		{"guild", "18446744073709551615", "chat", nil, nil, false},
		{"team", "Aa_012-9", "chat", nil, nil, false},
		{"bot_account", "-100", "forum_topic", nil, new("topic"), true},
		{"bot_account", "-100", "forum_topic", new("1"), nil, true},
		{"bot_account", "-100", "forum_topic", new("01"), new("topic"), true},
		{"bot_account", "-100", "forum_topic", new("2147483648"), new("topic"), true},
		{"bot_account", "-100", "forum_general", new("0"), nil, true},
		{"bot_account", "-100", "chat", new(""), nil, true},
		{"bot_account", "0", "chat", nil, nil, true},
		{"bot_account", "1", "broadcast", nil, nil, true},
		{"bot_account", "-01", "broadcast", nil, nil, true},
		{"team", "invalid chat", "chat", nil, nil, true},
		{"team", strings.Repeat("A", 256), "chat", nil, nil, true},
		{"team", "abc", "unknown", nil, nil, true},
		{"guild", "42", "chat", nil, new(" x"), true},
		{"guild", "42", "chat", nil, new("a\tb"), true},
		{"guild", "42", "chat", nil, new(""), true},
		{"guild", "42", "chat", nil, new(strings.Repeat("Б", 129)), true},
		{"guild", "001", "chat", nil, nil, true},
		{"workspace", "U123", "chat", nil, nil, true},
		{"unknown", "C123", "chat", nil, nil, true},
	} {
		in := tcInput()
		in.Address.Scope.Kind, in.Address.ChatID, in.Address.Kind = tc.scope, tc.chat, tc.kind
		in.Address.TopicID, in.Label = tc.topic, tc.label
		if err := in.Validate(); (err != nil) != tc.invalid {
			t.Errorf("scope %q chat %q kind %q: %v, invalid=%v", tc.scope, tc.chat, tc.kind, err, tc.invalid)
		}
	}
	for _, id := range []string{"", " surrounding ", "x\ny", strings.Repeat("s", 513)} {
		in := tcInput()
		in.Address.Scope.ID = id
		if err := in.Validate(); err == nil {
			t.Error("accepted invalid scope ID")
		}
	}
	in := tcInput()
	in.Address.BotID = "bad-id"
	if err := in.Validate(); err == nil {
		t.Error("accepted invalid bot UUID")
	}
}
