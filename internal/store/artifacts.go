package store

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	contract "github.com/Yud/minimill/internal/contracts/store"
)

// Artifacts keeps run files under <root>/<run>/steps/<step>/<attempt>/<name>.
type Artifacts struct{ root string }

var _ contract.Artifacts = (*Artifacts)(nil)

// Names are single path elements, so nothing can escape a run's folder.
var (
	safeName  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	safeRunID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
)

// Path returns where a file is, whether or not it exists.
func (a *Artifacts) Path(run contract.RunID, step contract.StepID, attempt int, name string) (string, error) {
	if !safeRunID.MatchString(string(run)) {
		return "", fmt.Errorf("artifacts: invalid run id %q", run)
	}
	if step <= 0 || attempt <= 0 {
		return "", fmt.Errorf("artifacts: step and attempt must be positive")
	}
	if !safeName.MatchString(name) || name == "." || name == ".." {
		return "", fmt.Errorf("artifacts: invalid file name %q", name)
	}
	return filepath.Join(a.root, string(run), "steps", strconv.FormatInt(int64(step), 10), strconv.Itoa(attempt), name), nil
}

// filesDir is the folder, in an attempt's folder, that holds the files a
// step created.
const filesDir = "files"

// filePath is where a file a step created is.
func (a *Artifacts) filePath(run contract.RunID, step contract.StepID, attempt int, name string) (string, error) {
	p, err := a.Path(run, step, attempt, name)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), filesDir, name), nil
}

func (a *Artifacts) open(run contract.RunID, step contract.StepID, attempt int, name string, flag int) (*os.File, error) {
	p, err := a.Path(run, step, attempt, name)
	if err != nil {
		return nil, err
	}
	return create(p, flag)
}

func create(p string, flag int) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(p, flag, 0o600)
}

// CreateFile creates or truncates a file a step created.
func (a *Artifacts) CreateFile(run contract.RunID, step contract.StepID, attempt int, name string) (io.WriteCloser, error) {
	p, err := a.filePath(run, step, attempt, name)
	if err != nil {
		return nil, err
	}
	return create(p, os.O_CREATE|os.O_TRUNC|os.O_WRONLY)
}

// OpenFile opens a file a step created, for reading.
func (a *Artifacts) OpenFile(run contract.RunID, step contract.StepID, attempt int, name string) (io.ReadSeekCloser, error) {
	p, err := a.filePath(run, step, attempt, name)
	if err != nil {
		return nil, err
	}
	return os.Open(p)
}

// Create creates or truncates a file.
func (a *Artifacts) Create(run contract.RunID, step contract.StepID, attempt int, name string) (io.WriteCloser, error) {
	return a.open(run, step, attempt, name, os.O_CREATE|os.O_TRUNC|os.O_WRONLY)
}

// Append opens a file for appending, creating it if needed.
func (a *Artifacts) Append(run contract.RunID, step contract.StepID, attempt int, name string) (io.WriteCloser, error) {
	return a.open(run, step, attempt, name, os.O_CREATE|os.O_APPEND|os.O_WRONLY)
}

// Open opens a file for reading.
func (a *Artifacts) Open(run contract.RunID, step contract.StepID, attempt int, name string) (io.ReadCloser, error) {
	p, err := a.Path(run, step, attempt, name)
	if err != nil {
		return nil, err
	}
	return os.Open(p)
}

// RemoveRun deletes a run's files.
func (a *Artifacts) RemoveRun(run contract.RunID) error {
	if !safeRunID.MatchString(string(run)) {
		return fmt.Errorf("artifacts: invalid run id %q", run)
	}
	return os.RemoveAll(filepath.Join(a.root, string(run)))
}
