package core

import (
	"testing"

	"github.com/Yud/minimill/internal/contracts/agent"
	"github.com/Yud/minimill/internal/contracts/connector"
)

// A connector's failure says why in words, and keeps its raw error.
func TestConnectorFailureWhy(t *testing.T) {
	for kind, want := range map[connector.ErrorKind]string{
		connector.ErrUnauthorized: "GitHub rejected the credentials",
		connector.ErrRateLimited:  "GitHub's rate limit was reached",
		connector.ErrUnavailable:  "GitHub couldn't be reached",
		connector.ErrInvalidInput: "",
	} {
		f := connectorFailure(connector.Errorf(kind, "raw words"), "GitHub")
		if f.Why != want || f.Error != string(kind)+": raw words" {
			t.Errorf("%s: why = %q, error = %q", kind, f.Why, f.Error)
		}
	}
}

// A question's title is one line; without one, it's the question.
func TestQuestionTitle(t *testing.T) {
	if got := questionTitle(agent.Question{Title: " Pick a\n database ", Question: "Which?"}); got != "Pick a database" {
		t.Errorf("title = %q", got)
	}
	if got := questionTitle(agent.Question{Title: " ", Question: "Which?"}); got != "Which?" {
		t.Errorf("title = %q", got)
	}
}
