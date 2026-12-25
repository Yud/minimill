package core

import (
	"errors"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/contracts/connector"
)

func TestNextPollIn(t *testing.T) {
	t.Parallel()
	failed := errors.New("down")
	for _, c := range []struct {
		name       string
		every      time.Duration
		failures   int
		err        error
		retryAfter time.Duration
		want       time.Duration
	}{
		{"success", time.Minute, 0, nil, 0, time.Minute},
		{"first failure", time.Minute, 1, failed, 0, time.Minute},
		{"third failure doubles twice", time.Minute, 3, failed, 0, 4 * time.Minute},
		{"capped", time.Minute, 20, failed, 0, maxBackoff},
		{"an interval past the cap stays", 2 * time.Hour, 3, failed, 0, 2 * time.Hour},
		{"retry_after on a success", time.Minute, 0, nil, 10 * time.Minute, 10 * time.Minute},
		{"rate limited", time.Minute, 1, &connector.Error{Kind: connector.ErrRateLimited, RetryAfter: 3 * time.Hour}, 0, 3 * time.Hour},
		{"retry_after shorter than the backoff", time.Minute, 4, failed, 2 * time.Minute, 8 * time.Minute},
	} {
		if got := nextPollIn(c.every, c.failures, c.err, c.retryAfter); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// eventFor splits a shared poll's events among the scopes that shared it.
func TestEventFor(t *testing.T) {
	t.Parallel()
	own := map[string]bool{"issues.search#aaaa": true, "github:acme/app#1": true}
	watched := map[string]bool{"github:acme/app#1": true, "github:acme/app#2": true}
	for _, c := range []struct {
		name string
		e    connector.Event
		want bool
	}{
		{"its own watch reported it", connector.Event{Watches: []string{"issues.search#aaaa"}}, true},
		{"another scope's watch reported it", connector.Event{Watches: []string{"issues.search#bbbb"}}, false},
		{"a PR it watches", connector.Event{Resource: "github:acme/app#1"}, true},
		{"a PR another scope watches", connector.Event{Resource: "github:acme/app#2"}, false},
		{"no watch named, not a watched resource", connector.Event{Resource: "asana:123"}, true},
	} {
		if got := eventFor(c.e, own, watched); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
