package config

import (
	"encoding/json"
	"path/filepath"
	"time"

	"github.com/Yud/minimill/internal/contracts/base"
	contract "github.com/Yud/minimill/internal/contracts/config"
)

// layer merges config files, outermost first, into the settings for path.
// Objects merge key by key, and inner values win; lists and scalars are
// replaced. A connector's credential and a runtime's login are replaced as
// a whole.
func layer(path contract.RepoPath, files []configFile) (contract.Settings, error) {
	merged := map[string]any{}
	scopes := map[string]base.Scope{} // connector → innermost scope that configures it
	logins := map[string]base.Scope{} // runtime → innermost scope that declares its login
	s := contract.Settings{Path: path}
	for _, f := range files {
		s.Sources = append(s.Sources, f.path)
		doc, _ := f.doc.(map[string]any)
		if doc == nil {
			continue
		}
		own := map[string]any{}
		for k, v := range doc {
			if k != "repos" {
				own[k] = v
			}
		}
		// Settings for this repo, keyed by its path relative to the
		// config's folder, apply on top of the file's own.
		if repos, ok := doc["repos"].(map[string]any); ok && f.scope != base.Everywhere {
			if rel, err := filepath.Rel(string(f.scope), string(path)); err == nil {
				if r, ok := repos[filepath.ToSlash(rel)].(map[string]any); ok {
					mergeInto(own, r, nil)
				}
			}
		}
		if l, ok := doc["limits"].(map[string]any); ok {
			if n, ok := intValue(l["agents"]); ok {
				s.AgentLimits = append(s.AgentLimits, contract.AgentLimit{Scope: f.scope, Max: n})
			}
		}
		if conns, ok := own["connectors"].(map[string]any); ok {
			for name := range conns {
				scopes[name] = f.scope
			}
		}
		if rts, ok := own["runtimes"].(map[string]any); ok {
			for name, v := range rts {
				if rt, _ := v.(map[string]any); rt["login"] != nil {
					logins[name] = f.scope
				}
			}
		}
		mergeInto(merged, own, nil)
	}

	if len(s.AgentLimits) == 0 || s.AgentLimits[0].Scope != base.Everywhere {
		s.AgentLimits = append([]contract.AgentLimit{{Scope: base.Everywhere, Max: contract.DefaultAgentLimit}}, s.AgentLimits...)
	}

	raw, err := json.Marshal(merged)
	if err != nil {
		return s, err
	}
	var y settingsYAML
	if err := json.Unmarshal(raw, &y); err != nil {
		return s, err
	}
	s.Runtime = y.Runtime
	if s.Runtime == "" {
		s.Runtime = contract.DefaultRuntime
	}
	s.Git = contract.Git{UserName: y.Git.UserName, UserEmail: y.Git.UserEmail}
	s.Env = contract.Env{Pass: y.Env.Pass}
	s.Agents = y.Agents
	s.Workflows = y.Workflows
	s.Interfaces = y.Interfaces
	s.Repo = contract.Repo{Base: y.Base, Commands: y.Commands, Setup: y.Setup}
	s.BaseFromTicket = y.BaseFromTicket
	s.Strict = y.Strict
	s.StrictOff = y.StrictOff
	s.KeepRunDays = contract.DefaultKeepRunDays
	if days, ok := intValue(y.KeepRunData); ok && days > 0 {
		s.KeepRunDays = days
	} else if y.KeepRunData == "forever" {
		s.KeepRunDays, s.KeepRunForever = 0, true
	}
	for name, rt := range y.Runtimes {
		if rt.Login == nil {
			continue
		}
		if s.Runtimes == nil {
			s.Runtimes = map[string]contract.RuntimeSettings{}
		}
		s.Runtimes[name] = contract.RuntimeSettings{Login: &contract.RuntimeLogin{Kind: rt.Login.Kind, Ref: rt.Login.Ref, Scope: logins[name]}}
	}
	s.Connectors = map[string]contract.Connector{}
	for name, c := range y.Connectors {
		cc := contract.Connector{Name: name, Scope: scopes[name], Config: c.Config}
		if len(cc.Config) == 0 {
			cc.Config = json.RawMessage("{}")
		}
		if c.Credential != nil {
			cc.Credential = &contract.Credential{Kind: c.Credential.Kind, Username: c.Credential.Username, Ref: c.Credential.Ref}
		}
		if c.PollEvery != "" {
			// The schema checked the format.
			d, _ := time.ParseDuration(c.PollEvery)
			cc.PollEvery = max(d, contract.MinPollEvery)
		}
		s.Connectors[name] = cc
	}
	return s, nil
}

// atomic lists the keys whose values are replaced as a whole rather than
// merged: a credential's kind, username and ref come from one place, and
// so do a login's kind and ref.
func atomic(path []string) bool {
	return len(path) == 3 && (path[0] == "connectors" && path[2] == "credential" ||
		path[0] == "runtimes" && path[2] == "login")
}

func mergeInto(dst, src map[string]any, path []string) {
	for k, v := range src {
		p := append(path[:len(path):len(path)], k)
		sv, srcObj := v.(map[string]any)
		dv, dstObj := dst[k].(map[string]any)
		if srcObj && dstObj && !atomic(p) {
			mergeInto(dv, sv, p)
			continue
		}
		if srcObj {
			cp := map[string]any{}
			mergeInto(cp, sv, p)
			dst[k] = cp
			continue
		}
		dst[k] = v
	}
}

type settingsYAML struct {
	Runtime    string            `json:"runtime"`
	Interfaces map[string]string `json:"interfaces"`
	Connectors map[string]struct {
		Config     json.RawMessage `json:"config"`
		PollEvery  string          `json:"poll_every"`
		Credential *struct {
			Kind     string `json:"kind"`
			Username string `json:"username"`
			Ref      string `json:"ref"`
		} `json:"credential"`
	} `json:"connectors"`
	Runtimes map[string]struct {
		Login *struct {
			Kind string `json:"kind"`
			Ref  string `json:"ref"`
		} `json:"login"`
	} `json:"runtimes"`
	Git struct {
		UserName  string `json:"user_name"`
		UserEmail string `json:"user_email"`
	} `json:"git"`
	Env struct {
		Pass []string `json:"pass"`
	} `json:"env"`
	Agents    map[string]contract.AgentOverride    `json:"agents"`
	Workflows map[string]contract.WorkflowSettings `json:"workflows"`
	Base      string                               `json:"base"`
	Commands  map[string]string                    `json:"commands"`
	Setup     string                               `json:"setup"`
	// BaseFromTicket comes only from the project's settings (load).
	BaseFromTicket *contract.BaseRule `json:"base_from_ticket"`
	// Strict comes only from the project's settings (load).
	Strict bool `json:"strict"`
	// StrictOff comes only from the project's settings (load).
	StrictOff []string `json:"strict_off"`
	// KeepRunData comes only from the project's settings (load): a number
	// of days, or "forever".
	KeepRunData any `json:"keep_run_data"`
}

// intValue reads a whole number as YAML or JSON decoded it.
func intValue(v any) (int, bool) {
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	case int:
		return n, true
	case int64:
		return int(n), true
	case uint64:
		return int(n), true
	case float64:
		return int(n), n == float64(int(n))
	}
	return 0, false
}
