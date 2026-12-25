//go:build darwin || linux

package proc

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/contracts/base"
)

func sh(script string) base.ProcSpec {
	return base.ProcSpec{Path: "/bin/sh", Args: []string{"-c", script}, Name: "test"}
}

func TestStream(t *testing.T) {
	s := &Supervisor{}
	var out bytes.Buffer
	code, err := s.Stream(context.Background(), sh("echo one; echo two >&2; echo three; exit 4"), &out)
	if err != nil || code != 4 {
		t.Fatalf("code %d, err %v", code, err)
	}
	if out.String() != "one\ntwo\nthree\n" {
		t.Errorf("output %q", out.String())
	}
	if out.Len() == 0 {
		t.Fatal("no output")
	}
}

func TestStreamDoesntWaitForBackgroundChildren(t *testing.T) {
	start := time.Now()
	code, err := (&Supervisor{}).Stream(context.Background(), sh("sleep 30 & echo done"), &bytes.Buffer{})
	if err != nil || code != 0 {
		t.Fatalf("code %d, err %v", code, err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %s", d)
	}
}

func TestStreamKillsTheTreeWhenCtxEnds(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := (&Supervisor{}).Stream(ctx, sh("sleep 30 & sleep 30"), &bytes.Buffer{})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %s", d)
	}
}
