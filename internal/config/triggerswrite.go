package config

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/goccy/go-yaml"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

// Writing triggers: the GUI and the chief
// create, change and delete them one at a time, each against the version
// of the file they read, so two editors never overwrite each other.

// TriggersVersion returns the hash of the triggers file, or "" if there's
// none: what SaveTrigger and DeleteTrigger take as the version you read.
func (r *Registry) TriggersVersion() (string, error) {
	b, err := os.ReadFile(r.TriggersFile())
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return hashBytes(b), nil
}

// SaveTrigger creates a trigger (t.ID empty: Minimill gives it one) or
// replaces the one with t.ID. hash is the version of the file you read
// (TriggersVersion); ErrChanged if it changed since. A trigger with
// problems isn't written: the problems are returned. Every trigger in the
// file is written with its id, so derived ids become fixed.
func (r *Registry) SaveTrigger(t contract.Trigger, hash string) (contract.Trigger, error) {
	return r.saveTrigger(t, hash, false)
}

// RestoreTrigger adds a trigger with the id it had, which no trigger in
// the file may have now: undoing a delete, so its past decisions still
// count. ErrChanged if the file changed since hash.
func (r *Registry) RestoreTrigger(t contract.Trigger, hash string) (contract.Trigger, error) {
	if t.ID == "" {
		return contract.Trigger{}, errors.New("restoring a trigger needs its id")
	}
	return r.saveTrigger(t, hash, true)
}

// TriggersByProjectID rewrites the triggers file so each trigger names its
// project by id, as Minimill writes them, instead of by name: a rename then
// doesn't break it. A file that already does is left alone.
func (r *Registry) TriggersByProjectID() error {
	r.triggersMu.Lock()
	b, err := os.ReadFile(r.TriggersFile())
	r.triggersMu.Unlock()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	list, problems := r.readTriggers()
	if problems.Errors() != nil {
		return fmt.Errorf("%s has problems; fix them first: %w", r.TriggersFile(), problems.Errors())
	}
	want, err := renderTriggers(list)
	if err != nil {
		return err
	}
	if string(want) == string(b) {
		return nil
	}
	return r.editTriggers(hashBytes(b), func(l []contract.Trigger) ([]contract.Trigger, string, error) { return l, "", nil }, nil)
}

func (r *Registry) saveTrigger(t contract.Trigger, hash string, restore bool) (contract.Trigger, error) {
	var saved contract.Trigger
	// Written with the project's id, which a rename doesn't change.
	if p, err := r.Project(t.Project); err == nil {
		t.Project = p.ID
	}
	// Written by id when the workflow has one; the read-back check
	// reports one that can't be found.
	if infos, err := r.Workflows(t.Project); err == nil {
		t.WorkflowID = ""
		_ = resolveWorkflow(&t, infos)
	}
	err := r.editTriggers(hash, func(list []contract.Trigger) ([]contract.Trigger, string, error) {
		if t.ID == "" {
			t.ID = newTriggerID(list)
			return append(list, t), t.ID, nil
		}
		if restore {
			if slices.ContainsFunc(list, func(o contract.Trigger) bool { return o.ID == t.ID }) {
				return nil, "", fmt.Errorf("trigger %s exists already: %w", t.ID, contract.ErrChanged)
			}
			return append(list, t), t.ID, nil
		}
		for i := range list {
			if list[i].ID == t.ID {
				list[i] = t
				return list, t.ID, nil
			}
		}
		return nil, "", fmt.Errorf("trigger %s: %w", t.ID, contract.ErrNotFound)
	}, func(after []contract.Trigger) {
		for _, a := range after {
			if a.ID == t.ID {
				saved = a
			}
		}
	})
	return saved, err
}

// DeleteTrigger deletes a trigger at the version of the file you read.
func (r *Registry) DeleteTrigger(id, hash string) error {
	return r.editTriggers(hash, func(list []contract.Trigger) ([]contract.Trigger, string, error) {
		i := slices.IndexFunc(list, func(t contract.Trigger) bool { return t.ID == id })
		if i < 0 {
			return nil, "", fmt.Errorf("trigger %s: %w", id, contract.ErrNotFound)
		}
		return slices.Delete(list, i, i+1), "", nil
	}, nil)
}

// editTriggers applies edit to the file's triggers and writes them, if the
// file is still at hash and the edited trigger (by id) has no problems
// afterwards. done gets the triggers as read back.
func (r *Registry) editTriggers(hash string, edit func([]contract.Trigger) ([]contract.Trigger, string, error), done func([]contract.Trigger)) error {
	r.triggersMu.Lock()
	defer r.triggersMu.Unlock()
	file := r.TriggersFile()
	old, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	current := ""
	if err == nil {
		current = hashBytes(old)
	}
	if current != hash {
		return fmt.Errorf("%s: %w", file, contract.ErrChanged)
	}
	list, problems := r.readTriggers()
	if problems.Errors() != nil {
		return fmt.Errorf("%s has problems; fix them first: %w", file, problems.Errors())
	}
	list, id, err := edit(list)
	if err != nil {
		return err
	}
	data, err := renderTriggers(list)
	if err != nil {
		return err
	}
	if err := writeFile(file, data); err != nil {
		return err
	}
	after, problems := r.readTriggers()
	if problems.Errors() == nil && id != "" {
		i := slices.IndexFunc(after, func(t contract.Trigger) bool { return t.ID == id })
		if i >= 0 {
			// Only the trigger's own problems and its workflow's: another
			// workflow's mustn't stop you saving this one.
			if after[i].Broken != "" {
				problems = contract.Problems{{Position: after[i].Source, Message: after[i].Broken}}
			} else {
				problems = r.TriggerProblems(after[i]).Errors()
			}
		}
	}
	if problems.Errors() != nil {
		if old == nil {
			_ = os.Remove(file)
		} else {
			_ = writeFile(file, old)
		}
		return problems.Errors()
	}
	if done != nil {
		done(after)
	}
	return nil
}

// renderTriggers writes triggers as the file has them, keys in a fixed
// order, empty ones left out. A workflow is written by id when it has one.
func renderTriggers(list []contract.Trigger) ([]byte, error) {
	out := make([]yaml.MapSlice, 0, len(list))
	for _, t := range list {
		m := yaml.MapSlice{{Key: "id", Value: t.ID}}
		if !t.Enabled {
			m = append(m, yaml.MapItem{Key: "enabled", Value: false})
		}
		wf := t.Workflow
		if t.WorkflowID != "" {
			wf = t.WorkflowID
		}
		m = append(m, yaml.MapItem{Key: "workflow", Value: wf}, yaml.MapItem{Key: "project", Value: t.Project})
		on := yaml.MapSlice{{Key: "event", Value: t.On.Event}}
		if len(t.On.With) > 0 {
			var with yaml.MapSlice
			for _, k := range sortedKeys(t.On.With) {
				with = append(with, yaml.MapItem{Key: k, Value: t.On.With[k]})
			}
			on = append(on, yaml.MapItem{Key: "with", Value: with})
		}
		if t.On.If != "" {
			on = append(on, yaml.MapItem{Key: "if", Value: t.On.If})
		}
		m = append(m, yaml.MapItem{Key: "on", Value: on})
		var wi yaml.MapSlice
		if t.WorkItem.Key != "" {
			wi = append(wi, yaml.MapItem{Key: "key", Value: t.WorkItem.Key})
		}
		if t.WorkItem.Create != createWorkItem(nil, t.WorkItem.Match) { // only what differs from the default
			wi = append(wi, yaml.MapItem{Key: "create", Value: t.WorkItem.Create})
		}
		if t.WorkItem.Match != "" && t.WorkItem.Match != "key" {
			wi = append(wi, yaml.MapItem{Key: "match", Value: t.WorkItem.Match})
		}
		if len(wi) > 0 {
			m = append(m, yaml.MapItem{Key: "work_item", Value: wi})
		}
		if len(t.Inputs) > 0 {
			var in yaml.MapSlice
			for _, k := range sortedKeys(t.Inputs) {
				in = append(in, yaml.MapItem{Key: k, Value: t.Inputs[k]})
			}
			m = append(m, yaml.MapItem{Key: "inputs", Value: in})
		}
		if t.Repeat != "" && t.Repeat != "never" {
			m = append(m, yaml.MapItem{Key: "repeat", Value: t.Repeat})
		}
		if t.When != "" {
			m = append(m, yaml.MapItem{Key: "when", Value: t.When})
		}
		out = append(out, m)
	}
	body, err := yaml.Marshal(yaml.MapSlice{{Key: "version", Value: formatVersion}, {Key: "triggers", Value: out}})
	if err != nil {
		return nil, err
	}
	header := "# Minimill's triggers: on an event, run a workflow on a project.\n# Written by the GUI and the chief.\n"
	if len(list) == 0 {
		return []byte(header + "version: 1\ntriggers: []\n"), nil
	}
	return append([]byte(header), body...), nil
}

// newTriggerID returns a fresh id no trigger in list has.
func newTriggerID(list []contract.Trigger) string {
	for {
		b := make([]byte, 10)
		_, _ = rand.Read(b)
		for i := range b {
			b[i] = idAlphabet[int(b[i])%len(idAlphabet)]
		}
		id := "trg_" + string(b)
		if !slices.ContainsFunc(list, func(t contract.Trigger) bool { return t.ID == id }) {
			return id
		}
	}
}
