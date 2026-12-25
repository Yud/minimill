package config

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

// A project's own files live in ~/.minimill/projects/<id>/, named after its
// id so a rename doesn't move them:
//
//	settings.yaml  its settings
//	.env           tokens pasted in the GUI
//	checkout       the checkout's path, so adding it again after removing
//	               it finds its files

var projectID = regexp.MustCompile(`^prj_[a-z2-7]{16}$`)

// newProjectID returns a fresh id: prj_ and 16 random characters.
func newProjectID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = idAlphabet[int(b[i])%len(idAlphabet)]
	}
	return "prj_" + string(b)
}

// legacyProjectID is the id of an entry written before projects had ids,
// derived from its name so it's the same every time it's read until the
// file is next written with it.
func legacyProjectID(name string) string {
	sum := sha256.Sum256([]byte("minimill-project:" + name))
	b := make([]byte, 16)
	for i := range b {
		b[i] = idAlphabet[int(sum[i])%len(idAlphabet)]
	}
	return "prj_" + string(b)
}

// ProjectDir is the folder of a project's own files.
func (r *Registry) ProjectDir(p contract.Project) string {
	return filepath.Join(r.opts.Dir, "projects", p.ID)
}

// ProjectSettingsFile is the path of a project's settings. Settings kept
// under the project's name, as before projects had ids, are moved here.
func (r *Registry) ProjectSettingsFile(p contract.Project) string {
	file := filepath.Join(r.ProjectDir(p), "settings.yaml")
	legacy := filepath.Join(r.opts.Dir, "projects", p.Name+".yaml")
	if _, err := os.Stat(file); errors.Is(err, os.ErrNotExist) {
		if _, err := os.Stat(legacy); err == nil && r.ensureProjectDir(p) == nil {
			_ = os.Rename(legacy, file)
		}
	}
	return file
}

// ProjectEnvFile is the .env file that keeps a project's pasted tokens.
func (r *Registry) ProjectEnvFile(p contract.Project) string {
	return filepath.Join(r.ProjectDir(p), ".env")
}

// EnsureProjectDir makes the project's folder, readable only by you, and
// notes its checkout in it.
func (r *Registry) ensureProjectDir(p contract.Project) error {
	dir := r.ProjectDir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "checkout"), []byte(string(p.Path)+"\n"), 0o600)
}

// EnsureProjectDir makes a project's folder before Minimill writes in it.
func (r *Registry) EnsureProjectDir(p contract.Project) error { return r.ensureProjectDir(p) }

// idFor is the id for a checkout being added: that of a removed project
// whose folder notes this checkout, so its settings and tokens come back,
// or a fresh one.
func (r *Registry) idFor(checkout string, current []contract.Project) string {
	used := map[string]bool{}
	for _, p := range current {
		used[p.ID] = true
	}
	dirs, _ := os.ReadDir(filepath.Join(r.opts.Dir, "projects"))
	for _, d := range dirs {
		if !d.IsDir() || used[d.Name()] || !projectID.MatchString(d.Name()) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(r.opts.Dir, "projects", d.Name(), "checkout"))
		if err == nil && strings.TrimSpace(string(b)) == checkout {
			return d.Name()
		}
	}
	return newProjectID()
}
