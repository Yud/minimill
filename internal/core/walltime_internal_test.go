package core

import (
	"encoding/json"
	"testing"
)

// A time a step saves must be the same live and on replay: == also
// compares the monotonic reading, which saving drops.
func TestWallNowSurvivesSaving(t *testing.T) {
	now := wallNow()
	if now != now.Round(0) {
		t.Fatalf("%v has a monotonic reading", now)
	}
	b, err := json.Marshal(now)
	if err != nil {
		t.Fatal(err)
	}
	saved := now
	if err := json.Unmarshal(b, &saved); err != nil {
		t.Fatal(err)
	}
	if !saved.Equal(now) {
		t.Fatalf("saved %v, was %v", saved, now)
	}
}
