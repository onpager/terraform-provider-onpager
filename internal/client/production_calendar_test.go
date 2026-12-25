package client_test

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/onpager/terraform-provider-onpager/internal/client"
)

const noManualYear = `{"country_code":"RU","year":2028,"revision":0,"has_manual":false,"has_source":false,"weekend_days":[6,7],"source_days":[],"manual_days":[]}`

func TestProductionCalendarAbsenceRequiresCompleteRead(t *testing.T) {
	key := client.ProductionCalendarKey{Country: "RU", Year: 2028}
	for name, body := range map[string]string{
		"absent":             noManualYear,
		"wrong year":         strings.Replace(noManualYear, "2028", "2029", 1),
		"unknown ownership":  strings.Replace(noManualYear, `"has_manual":false,`, "", 1),
		"missing source":     strings.Replace(noManualYear, `"source_days":[],`, "", 1),
		"missing revision":   strings.Replace(noManualYear, `"revision":0,`, "", 1),
		"unversioned manual": strings.Replace(noManualYear, `"has_manual":false`, `"has_manual":true`, 1),
		"invalid weekday":    strings.Replace(noManualYear, "[6,7]", "[7,7]", 1),
		"stale tag":          strings.Replace(noManualYear, `"revision":0`, `"revision":4`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) })
			got, err := c.GetProductionCalendar(t.Context(), key)
			if (err == nil) != (name == "absent") || got.HasManual {
				t.Errorf("unexpected manual declaration result: %v", err)
			}
		})
	}
}

func TestProductionCalendarWriteConflictsAndLostReceipt(t *testing.T) {
	key := client.ProductionCalendarKey{Country: "RU", Year: 2028}
	for _, status := range []int{200, 403, 409, 412} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var requests []string
			c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
				requests = append(requests, r.Method)
				if r.Method == "GET" {
					io.WriteString(w, noManualYear)
					return
				}
				if r.Header.Get("If-Match") != `"7"` {
					t.Error("wrong saved year revision")
				}
				w.WriteHeader(status)
				if status == 200 {
					io.WriteString(w, `{"revision":8}`)
				} else {
					io.WriteString(w, `{"error":{"code":"conflict"}}`)
				}
			})
			// A bad success receipt keeps the known key, but cannot supply a revision.
			receipt, err := c.SaveProductionCalendar(t.Context(), key, 7, client.ManualCalendar{WeekendDays: []int64{}, ManualDays: []client.ProductionDay{}})
			if err == nil || receipt.Committed != (status == 200) || receipt.Revision != 0 {
				t.Errorf("unexpected commit status %v, %v", receipt, err)
			}
			err = c.DeleteProductionCalendar(t.Context(), key, 7)
			if status == 200 {
				if err != nil || fmt.Sprint(requests) != "[PUT DELETE GET]" {
					t.Errorf("missing confirmation: %v %v", err, requests)
				}
			} else if err == nil || fmt.Sprint(requests) != "[PUT DELETE]" {
				t.Errorf("failed write retried or ignored: %v %v", err, requests)
			}
		})
	}
}

func TestProductionCalendarRejectsInvalidInput(t *testing.T) {
	key := client.ProductionCalendarKey{Country: "RU", Year: 2028}
	leap := client.ProductionDay{Date: "2028-02-29", Kind: "shortened"}
	for _, days := range [][]client.ProductionDay{nil, {leap, leap}, {{Date: "2027-01-01", Kind: "working"}}, {{Date: "2028-02-30", Kind: "working"}}, {{Date: "2028-03-01", Kind: "invalid"}}} {
		if (client.ManualCalendar{WeekendDays: []int64{}, ManualDays: days}).Validate(key) == nil {
			t.Errorf("accepted invalid dates %v", days)
		}
	}
	for _, bad := range []client.ProductionCalendarKey{{Country: "ru", Year: 2028}, {Country: "RU&year=1", Year: 2028}, {Country: "RU", Year: 0}, {Country: "RU", Year: 10000}} {
		if bad.Valid() {
			t.Errorf("accepted invalid key %v", bad)
		}
	}
}
