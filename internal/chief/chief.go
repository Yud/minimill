// Package chief is the chief of staff: a chat
// with an agent that reads and explains
// everything in the project and proposes changes to workflows, agents and
// settings, which you apply with a button.
//
// The agent runs on the project's runtime with the chief-of-staff agent's
// instructions, in the project's checkout, read only: it may read files,
// and any edit or command it asks for is refused. Its tools call the
// daemon's own API, so it sees and does what the GUI does. A conversation
// is kept on disk until you start a new one; a session opened after a
// restart gets the earlier messages as context.
//
// A project has a conversation about the project, and one about each
// workflow, which the workflow editor shows (Key).
package chief

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Yud/minimill/internal/contracts/agent"
	configc "github.com/Yud/minimill/internal/contracts/config"
)

// AgentName is the agent the chief of staff runs: a built-in, which you
// can customize like any agent.
const AgentName = "chief-of-staff"

// Config is what the chief needs of the configuration.
type Config interface {
	Projects() []configc.Project
	Agents(project string) ([]configc.AgentInfo, error)
}

// Options configure the chief.
type Options struct {
	Agents agent.Runtimes
	Config Config
	// API is the daemon's API, which the tools call with Token.
	API   http.Handler
	Token string
	// Knowledge, if set, gives the vault tools of a project's folder: the
	// chief reads the project's knowledge vault with them. disabled is the
	// chief agent's disable_tools.
	Knowledge func(ctx context.Context, project configc.RepoPath, disabled []string) []agent.Tool
	// Dir holds the conversations: <project>.json for the project's, and
	// <project>/<topic>.json for the others.
	Dir string
	// OnChange is told when a conversation changes. It must not block for
	// long.
	OnChange func(k Key)
	Logger   *slog.Logger
}

// Message roles.
const (
	RoleUser      = "user"
	RoleAssistant = "assistant"
	// RoleProposal carries a Proposal.
	RoleProposal = "proposal"
	// RoleError says why a turn failed.
	RoleError = "error"
)

// Message is one entry of a conversation.
type Message struct {
	ID   string    `json:"id"`
	At   time.Time `json:"at"`
	Role string    `json:"role"`
	Text string    `json:"text,omitempty"`
	// Activity is what the agent is doing while it answers: its last tool
	// call. Not kept once the turn ends.
	Activity string    `json:"activity,omitempty"`
	Proposal *Proposal `json:"proposal,omitempty"`
}

// Key names a conversation: a project's, or one about something in it.
type Key struct {
	Project string `json:"project"`
	// Topic is empty for the project's conversation, workflow:<id> for a
	// workflow's (workflow:<name> for one that has no id yet), and
	// new:<id> for a workflow being created, which becomes the workflow's
	// once a proposal for it is applied.
	Topic string `json:"topic,omitempty"`
}

var (
	topicName = regexp.MustCompile(`^workflow:[a-z0-9][a-z0-9_-]{0,63}$`)
	topicNew  = regexp.MustCompile(`^new:[a-z0-9]{1,32}$`)
)

func (k Key) valid() error {
	if k.Topic == "" || topicName.MatchString(k.Topic) || topicNew.MatchString(k.Topic) {
		return nil
	}
	return fmt.Errorf("topic %q: empty, workflow:<name> or new:<id>", k.Topic)
}

// Workflow is the workflow a workflow's conversation is about, or "": its
// id, or its name if it has no id (resolve finds its name).
func (k Key) Workflow() string {
	name, _ := strings.CutPrefix(k.Topic, "workflow:")
	if name == k.Topic {
		return ""
	}
	return name
}

// creating says the conversation is about a workflow not yet made.
func (k Key) creating() bool { return strings.HasPrefix(k.Topic, "new:") }

// Proposal kinds.
const (
	KindWorkflow = "workflow"
	KindAgent    = "agent"
	KindSettings = "settings"
	KindImport   = "import"
	// KindTrigger: a trigger that starts the conversation's workflow.
	KindTrigger = "trigger"
)

// Proposal statuses.
const (
	StatusOpen      = "open"
	StatusApplied   = "applied"
	StatusDiscarded = "discarded"
	// StatusUndone: applied, then undone.
	StatusUndone = "undone"
)

// Proposal is a change the agent proposes, applied only when you say so.
type Proposal struct {
	Kind    string `json:"kind"`
	Name    string `json:"name,omitempty"`
	Summary string `json:"summary"`
	// Changes are a workflow proposal's change set: the workflow Name,
	// and the child workflows it creates, changes or deletes, each with
	// the version it started from.
	Changes []configc.WorkflowChange `json:"changes,omitempty"`
	// Applied says what applying the changes replaced, to undo them.
	Applied []configc.AppliedChange `json:"applied,omitempty"`
	// Workflow is a workflow's folder as it would be saved, with the
	// version it started from (empty for a new one): proposals made
	// before change sets.
	Workflow *configc.WorkflowEdit `json:"workflow,omitempty"`
	// Agent is an agent as it would be saved.
	Agent *configc.AgentEdit `json:"agent,omitempty"`
	// Settings are the project's settings file as it would be saved, and
	// SettingsHash the version it started from.
	Settings     map[string]any         `json:"settings,omitempty"`
	SettingsHash string                 `json:"settings_hash,omitempty"`
	Import       *configc.ImportRequest `json:"import,omitempty"`
	ImportItems  []configc.ImportItem   `json:"import_items,omitempty"`
	// Trigger is a trigger as it would be saved, nil when the proposal
	// deletes TriggerBefore; TriggerBefore is the trigger as it was when
	// proposed, nil for a new one. TriggerSaved is what applying saved,
	// to undo it.
	Trigger       *configc.Trigger `json:"trigger,omitempty"`
	TriggerBefore *configc.Trigger `json:"trigger_before,omitempty"`
	TriggerSaved  *configc.Trigger `json:"trigger_saved,omitempty"`
	// Diff is a unified diff from what was there when it was proposed to
	// what applying it saves.
	Diff   string `json:"diff"`
	Status string `json:"status"`
	// Error says why applying it failed, until it's applied.
	Error string `json:"error,omitempty"`
}

// Page is where you are in the GUI when you send a message, so "this
// workflow" means something.
type Page struct {
	// Path is the GUI's path, such as /runs/12.
	Path string `json:"path,omitempty"`
	// Workflow is the workflow open in the editor, and Draft its unsaved
	// files, if any.
	Workflow string                 `json:"workflow,omitempty"`
	Draft    []configc.WorkflowFile `json:"draft,omitempty"`
	// Run is the run on screen.
	Run string `json:"run,omitempty"`
	// Name is the name you gave the workflow you're creating, if any.
	Name string `json:"name,omitempty"`
}

// Conversation is a chat.
type Conversation struct {
	Project  string    `json:"project"`
	Topic    string    `json:"topic,omitempty"`
	Messages []Message `json:"messages"`
	// Busy says the agent is answering.
	Busy bool `json:"busy"`
}

// Errors.
var (
	ErrBusy        = errors.New("the chief of staff is still answering")
	ErrNotFound    = errors.New("no such proposal")
	ErrNotOpen     = errors.New("the proposal was already applied or discarded")
	ErrNotApplied  = errors.New("only an applied proposal can be undone")
	ErrBadMove     = errors.New("can't move the conversation")
	ErrUnknownProj = errors.New("unknown project")
)

// Chief runs the conversations.
type Chief struct {
	o Options

	mu    sync.Mutex
	convs map[Key]*conv
	// ctx ends when the chief closes, ending turns in progress.
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// conv is a conversation, as loaded.
type conv struct {
	key      Key
	project  string
	messages []Message
	busy     bool
	session  agent.Session
	// turnCancel cancels the turn in progress.
	turnCancel context.CancelFunc
	// cur is the index of the assistant message being written.
	cur int
}

// New returns a chief.
func New(o Options) (*Chief, error) {
	if o.Agents == nil || o.Config == nil || o.API == nil || o.Dir == "" {
		return nil, errors.New("chief: Agents, Config, API and Dir are required")
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	o.Logger = o.Logger.With("module", "chief")
	if o.OnChange == nil {
		o.OnChange = func(Key) {}
	}
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Chief{o: o, convs: map[Key]*conv{}, ctx: ctx, cancel: cancel}, nil
}

// Close ends every session and turn.
func (c *Chief) Close() error {
	c.cancel()
	c.mu.Lock()
	for _, cv := range c.convs {
		if cv.turnCancel != nil {
			cv.turnCancel()
		}
	}
	c.mu.Unlock()
	c.wg.Wait()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, cv := range c.convs {
		if cv.session != nil {
			_ = cv.session.Close()
			cv.session = nil
		}
	}
	return nil
}

// Conversation returns a conversation.
func (c *Chief) Conversation(k Key) (Conversation, error) {
	k = c.canon(k)
	c.mu.Lock()
	defer c.mu.Unlock()
	cv, err := c.load(k)
	if err != nil {
		return Conversation{}, err
	}
	return cv.snapshot(), nil
}

func (cv *conv) snapshot() Conversation {
	ms := make([]Message, len(cv.messages))
	copy(ms, cv.messages)
	for i := range ms {
		if ms[i].Proposal != nil {
			p := *ms[i].Proposal
			ms[i].Proposal = &p
		}
	}
	return Conversation{Project: cv.key.Project, Topic: cv.key.Topic, Messages: ms, Busy: cv.busy}
}

// Send adds your message and starts the agent's answer, which arrives in
// the conversation; OnChange says when it changes.
func (c *Chief) Send(k Key, text string, page Page) error {
	k = c.canon(k)
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("the message is empty")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ctx.Err() != nil {
		return errors.New("chief: closed")
	}
	cv, err := c.load(k)
	if err != nil {
		return err
	}
	if cv.busy {
		return ErrBusy
	}
	cv.messages = append(cv.messages, Message{ID: newID(), At: time.Now(), Role: RoleUser, Text: text})
	cv.messages = append(cv.messages, Message{ID: newID(), At: time.Now(), Role: RoleAssistant})
	cv.cur = len(cv.messages) - 1
	cv.busy = true
	ctx, cancel := context.WithCancel(c.ctx)
	cv.turnCancel = cancel
	c.save(cv)
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer cancel()
		c.turn(ctx, cv, text, page)
	}()
	return nil
}

// Cancel stops the answer in progress, if any.
func (c *Chief) Cancel(k Key) error {
	k = c.canon(k)
	c.mu.Lock()
	cv := c.convs[k]
	var s agent.Session
	var cancel context.CancelFunc
	if cv != nil && cv.busy {
		s, cancel = cv.session, cv.turnCancel
	}
	c.mu.Unlock()
	if s != nil {
		_ = s.Cancel()
	}
	if cancel != nil {
		cancel()
	}
	return nil
}

// Reset starts a new conversation: the old one and its session end.
func (c *Chief) Reset(k Key) error {
	k = c.canon(k)
	c.mu.Lock()
	cv, err := c.load(k)
	if err != nil {
		c.mu.Unlock()
		return err
	}
	if cv.busy {
		c.mu.Unlock()
		return ErrBusy
	}
	s := cv.session
	cv.session, cv.messages = nil, nil
	c.save(cv)
	c.mu.Unlock()
	if s != nil {
		_ = s.Close()
	}
	return nil
}

// Move gives a workflow's conversation another topic: from its name to
// its id, once a workflow saved before ids has one. Its session ends: the
// next message starts one with the conversation so far. Moving an empty
// conversation does nothing; moving onto one that has messages is refused.
func (c *Chief) Move(from, to Key) error {
	from, to = c.canon(from), c.canon(to)
	if to.Workflow() == "" || to.Project != from.Project {
		return fmt.Errorf("%w: a conversation moves to a workflow:<name> topic in its own project", ErrBadMove)
	}
	if err := to.valid(); err != nil {
		return err
	}
	c.mu.Lock()
	cv, err := c.load(from)
	if err != nil {
		c.mu.Unlock()
		return err
	}
	if cv.busy {
		c.mu.Unlock()
		return ErrBusy
	}
	if len(cv.messages) == 0 {
		c.mu.Unlock()
		return nil
	}
	if there, err := c.load(to); err == nil && len(there.messages) > 0 {
		c.mu.Unlock()
		return fmt.Errorf("%w: %s already has a conversation", ErrBadMove, to.Topic)
	}
	s := cv.session
	cv.session = nil
	c.move(cv, to)
	c.save(cv)
	c.mu.Unlock()
	if s != nil {
		_ = s.Close()
	}
	return nil
}

// Discard marks a proposal discarded.
func (c *Chief) Discard(k Key, id string) error {
	k = c.canon(k)
	c.mu.Lock()
	defer c.mu.Unlock()
	cv, err := c.load(k)
	if err != nil {
		return err
	}
	m := cv.find(id)
	if m == nil || m.Proposal == nil {
		return ErrNotFound
	}
	if m.Proposal.Status != StatusOpen {
		return ErrNotOpen
	}
	m.Proposal.Status = StatusDiscarded
	c.save(cv)
	return nil
}

// Apply saves a proposal, through the same calls as the GUI's editors,
// with the version it started from: if the file changed since, nothing is
// overwritten and the error says so. Applying the first proposal of a
// workflow being created moves the conversation to the workflow's.
func (c *Chief) Apply(ctx context.Context, k Key, id string) (Key, error) {
	k = c.canon(k)
	p, cv, err := c.proposal(k, id, StatusOpen, ErrNotOpen)
	if err != nil {
		return k, err
	}
	applied, saved, err := c.apply(ctx, k.Project, p)
	// A new workflow's conversation goes to it, by the id it got on saving.
	ref := p.Name
	if err == nil && k.creating() && p.Kind == KindWorkflow {
		if id, _, ok := workflowRef(c.client(ctx, k.Project), p.Name); ok && id != "" {
			ref = id
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if m := cv.find(id); m != nil && m.Proposal != nil {
		if err != nil {
			m.Proposal.Error = err.Error()
		} else {
			m.Proposal.Status, m.Proposal.Error, m.Proposal.Applied, m.Proposal.TriggerSaved = StatusApplied, "", applied, saved
			if cv.key.creating() && p.Kind == KindWorkflow {
				c.move(cv, Key{Project: k.Project, Topic: "workflow:" + ref})
			}
		}
		c.save(cv)
	}
	return cv.key, err
}

// Undo puts back what an applied workflow or trigger proposal changed, if
// nothing changed it since.
func (c *Chief) Undo(ctx context.Context, k Key, id string) error {
	k = c.canon(k)
	p, cv, err := c.proposal(k, id, StatusApplied, ErrNotApplied)
	if err != nil {
		return err
	}
	api := c.client(ctx, k.Project)
	switch {
	case p.Kind == KindTrigger:
		err = undoTrigger(api, p)
	case len(p.Applied) == 0:
		return errors.New("this change can't be undone here: undo it in its editor")
	default:
		_, err = api.do(http.MethodPost, "/workflow-changes", map[string]any{"changes": configc.Undo(p.Applied)})
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if m := cv.find(id); m != nil && m.Proposal != nil {
		if err != nil {
			m.Proposal.Error = "Not undone: " + err.Error()
		} else {
			m.Proposal.Status, m.Proposal.Error = StatusUndone, ""
		}
		c.save(cv)
	}
	return err
}

// proposal returns a copy of a proposal in the status want.
func (c *Chief) proposal(k Key, id, want string, wrong error) (Proposal, *conv, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cv, err := c.load(k)
	if err != nil {
		return Proposal{}, nil, err
	}
	m := cv.find(id)
	if m == nil || m.Proposal == nil {
		return Proposal{}, nil, ErrNotFound
	}
	if m.Proposal.Status != want {
		return Proposal{}, nil, wrong
	}
	return *m.Proposal, cv, nil
}

// apply saves a proposal: what a workflow change set replaced, or the
// trigger saved, are kept to undo it.
func (c *Chief) apply(ctx context.Context, project string, p Proposal) ([]configc.AppliedChange, *configc.Trigger, error) {
	api := c.client(ctx, project)
	switch {
	case p.Kind == KindWorkflow && len(p.Changes) > 0:
		b, err := api.do(http.MethodPost, "/workflow-changes", map[string]any{"changes": p.Changes})
		if err != nil {
			return nil, nil, err
		}
		var res struct {
			Applied []configc.AppliedChange `json:"applied"`
		}
		return res.Applied, nil, json.Unmarshal(b, &res)
	case p.Kind == KindWorkflow:
		_, err := api.do(http.MethodPut, "/workflows/"+p.Name, p.Workflow)
		return nil, nil, err
	case p.Kind == KindAgent:
		_, err := api.do(http.MethodPut, "/agents/"+p.Name, p.Agent)
		return nil, nil, err
	case p.Kind == KindSettings:
		_, err := api.do(http.MethodPut, "/settings", map[string]any{"settings": p.Settings, "hash": p.SettingsHash})
		return nil, nil, err
	case p.Kind == KindImport:
		_, err := api.do(http.MethodPost, "/imports", p.Import)
		return nil, nil, err
	case p.Kind == KindTrigger:
		saved, err := applyTrigger(api, p)
		return nil, saved, err
	}
	return nil, nil, fmt.Errorf("unknown proposal kind %q", p.Kind)
}

// move gives a conversation another key, replacing any there. c.mu is
// held.
func (c *Chief) move(cv *conv, to Key) {
	if old := c.convs[to]; old != nil && old != cv {
		if old.session != nil {
			go old.session.Close()
		}
	}
	from := cv.key
	delete(c.convs, from)
	cv.key = to
	c.convs[to] = cv
	if err := os.Remove(c.file(from)); err != nil && !errors.Is(err, os.ErrNotExist) {
		c.o.Logger.Warn("moving the conversation", "from", from.Topic, "to", to.Topic, "err", err)
	}
	// Whoever shows the old one hears it changed: it's gone.
	c.o.OnChange(from)
}

// keyOf is the conversation's key now: applying a new workflow changes it,
// also while the agent answers.
func (c *Chief) keyOf(cv *conv) Key {
	c.mu.Lock()
	defer c.mu.Unlock()
	return cv.key
}

func (cv *conv) find(id string) *Message {
	for i := range cv.messages {
		if cv.messages[i].ID == id {
			return &cv.messages[i]
		}
	}
	return nil
}

// load returns a conversation, reading it from disk the first time.
// c.mu is held.
func (c *Chief) load(k Key) (*conv, error) {
	if cv := c.convs[k]; cv != nil {
		return cv, nil
	}
	if err := k.valid(); err != nil {
		return nil, err
	}
	if _, ok := c.project(k.Project); !ok {
		return nil, fmt.Errorf("%w %q", ErrUnknownProj, k.Project)
	}
	cv := &conv{key: k, project: k.Project}
	b, err := os.ReadFile(c.file(k))
	switch {
	case err == nil:
		var saved struct {
			Messages []Message `json:"messages"`
		}
		if err := json.Unmarshal(b, &saved); err != nil {
			c.o.Logger.Warn("unreadable conversation, starting a new one", "project", k.Project, "topic", k.Topic, "err", err)
		}
		cv.messages = saved.Messages
		// A turn cut off by a stop has no answer to wait for.
		for i := range cv.messages {
			cv.messages[i].Activity = ""
		}
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	c.convs[k] = cv
	return cv, nil
}

// project finds a project by its id or name.
func (c *Chief) project(ref string) (configc.Project, bool) {
	for _, p := range c.o.Config.Projects() {
		if p.ID == ref || p.Name == ref {
			return p, true
		}
	}
	return configc.Project{}, false
}

// projectName is a project's name, or ref if it's unknown.
func (c *Chief) projectName(ref string) string {
	if p, ok := c.project(ref); ok {
		return p.Name
	}
	return ref
}

// canon names the key's project by its id, which a rename doesn't
// change, if the project is known.
func (c *Chief) canon(k Key) Key {
	if p, ok := c.project(k.Project); ok && p.ID != "" {
		k.Project = p.ID
	}
	return k
}

// file is where a conversation is kept, under the project's id. One kept
// under the project's name, from before conversations were, moves there
// when it's first read.
func (c *Chief) file(k Key) string {
	file := func(project string) string {
		if k.Topic == "" {
			return filepath.Join(c.o.Dir, project+".json")
		}
		return filepath.Join(c.o.Dir, project, strings.ReplaceAll(k.Topic, ":", "-")+".json")
	}
	f := file(k.Project)
	if p, ok := c.project(k.Project); ok && p.Name != k.Project {
		if old := file(p.Name); fileExists(old) && !fileExists(f) {
			if err := os.MkdirAll(filepath.Dir(f), 0o700); err == nil {
				if err := os.Rename(old, f); err != nil {
					c.o.Logger.Warn("moving a conversation to its project's id", "from", old, "err", err)
				}
			}
		}
	}
	return f
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// save writes the conversation and says it changed. c.mu is held.
func (c *Chief) save(cv *conv) {
	file := c.file(cv.key)
	b, err := json.MarshalIndent(map[string]any{"messages": cv.messages}, "", " ")
	if err == nil {
		err = os.MkdirAll(filepath.Dir(file), 0o700)
	}
	if err == nil {
		tmp := file + ".tmp"
		if err = os.WriteFile(tmp, b, 0o600); err == nil {
			err = os.Rename(tmp, file)
		}
	}
	if err != nil {
		c.o.Logger.Warn("saving the conversation", "project", cv.key.Project, "topic", cv.key.Topic, "err", err)
	}
	c.o.OnChange(cv.key)
}

// changed says the conversation changed, without writing it: for an
// answer still being written. c.mu is held.
func (c *Chief) changed(cv *conv) {
	c.o.OnChange(cv.key)
}

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
