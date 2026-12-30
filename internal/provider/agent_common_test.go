package provider

import "testing"

func TestRequestIDs(t *testing.T) {
	first, second := newRequestID(), newRequestID()
	if !validID(first) || !validID(second) || first == second || first[14] != '4' {
		t.Fatal("expected independent canonical UUIDs for new configuration objects")
	}
}
