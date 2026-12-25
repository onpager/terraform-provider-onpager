package client

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAgentItemRequiresOneExactPage(t *testing.T) {
	const id = "11111111-2222-4333-8444-555555555555"
	const match = `{"id":"` + id + `","name":"example"}`
	for _, tc := range []struct {
		name             string
		status           int
		body             string
		present, invalid bool
	}{
		{"found", 200, `{"items":[` + match + `],"has_more":false}`, true, false},
		{"absent", 200, `{"items":[],"has_more":false}`, false, false},
		{"wrong UUID", 200, `{"items":[{"id":"11111111-2222-4333-8444-555555555556"}],"has_more":false}`, false, true},
		{"incomplete", 200, `{"items":[]}`, false, true},
		{"null collection", 200, `{"items":null,"has_more":false}`, false, true},
		{"multiple", 200, `{"items":[` + match + "," + match + `],"has_more":false}`, false, true},
		{"truncated", 200, `{"items":[],"has_more":true}`, false, true},
		{"duplicate fields", 200, `{"items":[` + match + `],"items":[],"has_more":false}`, false, true},
		{"denied", 403, `{"error":{"code":"forbidden","message":"hidden credential"}}`, false, true},
		{"route not found", 404, `{"error":{"code":"not_found"}}`, false, true},
		{"unexpected status", 202, `{"items":[],"has_more":false}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/v1/agent/scenarios" || r.URL.Query().Get("limit") != "2" || r.URL.Query().Get("filter") != `[{"field":"id","op":"equal","value":"`+id+`"}]` {
					t.Error("expected a direct server-side UUID match")
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			c, err := New(server.URL, "test")
			if err != nil {
				t.Fatal(err)
			}
			got, present, err := agentItem(t.Context(), c, "/v1/agent/scenarios", id)
			if (err != nil) != tc.invalid || present != tc.present || present && string(got) != match || !present && got != nil {
				t.Fatalf("presence %v, error %v", present, err)
			}
			if err != nil && strings.Contains(err.Error(), "hidden credential") {
				t.Fatal("server error message leaked")
			}
		})
	}
}

func TestAgentJSONObject(t *testing.T) {
	for _, s := range []string{"", "null", "[]", "{}{}", `{"x":{"a":1,"\u0061":2}}`, "{\"x\":\"\xff\"}"} {
		if ValidAgentJSONObject(s) || AgentJSONEqual(s, s) {
			t.Error("accepted a non-object or an ambiguous JSON document")
		}
	}
	if !ValidAgentJSONObject(" {} ") || !AgentJSONEqual(` { "obj":{"z":"\u0061","a":true}, "n":9007199254740993 } `, `{"n":9007199254740993,"obj":{"a":true,"z":"a"}}`) {
		t.Fatal("whitespace, escaped strings and object order must not create drift")
	}
	if AgentJSONEqual(`{"n":9007199254740993}`, `{"n":9007199254740992}`) || AgentJSONEqual(`{"a":[1,2]}`, `{"a":[2,1]}`) {
		t.Fatal("lost distinct numbers or reordered arrays")
	}
}

func TestAgentRevisionWriteRequiresConfirmation(t *testing.T) {
	for _, tc := range []struct {
		label            string
		status           int
		body             string
		committed, valid bool
	}{
		{"accepted", 200, `{"revision":4}`, true, true},
		{"stale", 409, `{"error":{"code":"conflict"}}`, false, false},
		{"missing", 200, `{}`, true, false},
		{"wrong revision", 200, `{"revision":3}`, true, false},
		{"wrong status", 202, `{"revision":4}`, true, false},
		{"ambiguous", 200, `{"revision":1,"revision":4}`, true, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Header.Get("If-Match") != "" || r.Method != "POST" {
					t.Error("wrong mutation contract")
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			c, err := New(server.URL, "test")
			if err != nil {
				t.Fatal(err)
			}
			got, err := c.agentRevisionWrite(t.Context(), http.MethodPost, "/v1/agent/profiles/11111111-2222-4333-8444-555555555555/disable", map[string]int64{"revision": 3}, 3)
			if (err == nil) != tc.valid || got.Committed != tc.committed || (got.Revision == 4) != tc.valid || calls != 1 {
				t.Fatalf("receipt %+v err %v calls %d", got, err, calls)
			}
		})
	}
}

func TestAgentJSONNumericEquality(t *testing.T) {
	for _, tc := range []struct {
		a, b  string
		equal bool
	}{
		{"1.0", "1", true}, {"-0", "0e0", true}, {"0.0300", "3e-2", true}, {"-100e-2", "-1", true},
		{"9.007199254740993e15", "9007199254740993", true}, {"1.00000000000000001", "1", false},
		{"1e2147483648", "1", false}, {"1e99999", "-1e99999", false}, {"1.23", "12.3", false},
	} {
		if AgentJSONEqual(`{"a":[`+tc.a+`]}`, `{"a":[`+tc.b+`]}`) != tc.equal {
			t.Errorf("%s versus %s", tc.a, tc.b)
		}
	}
	if AgentJSONEqual(`{"a":"1"}`, `{"a":1}`) {
		t.Fatal("string interpreted as a number")
	}
}
