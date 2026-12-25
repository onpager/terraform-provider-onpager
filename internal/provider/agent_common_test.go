package provider

import "testing"

func TestAgentIDs(t *testing.T) {
	first, second := newAgentID(), newAgentID()
	if !validID(first) || !validID(second) || first == second || first[14] != '4' {
		t.Fatal("expected independent canonical UUIDs for new configuration objects")
	}
}
