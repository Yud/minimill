package config

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing/fstest"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"

	contract "github.com/Yud/minimill/internal/contracts/config"
)

type importPlan struct {
	contract.ImportPreview
	accepted                 []Tier
	liveUsers, acceptedUsers map[string][]string
	before                   map[unit]importVersions
	source                   []Tier
	dest                     Tier
	// suffix ends a name that had to change, or with projectNames every
	// new name. trim is the source project's own suffix. root is the
	// kind:name that was asked for; the other items are its dependencies.
	suffix, trim, root      string
	projectNames            bool
	overwrite, sourceHashes map[string]string
	targets, requested      map[string]string
	preview                 bool
	reserved                map[string]bool
	files                   map[string][]contract.WorkflowFile
}

// inherited is the version the project uses from the shared folder or the
// built-ins: a copy of that name in the project would hide it.
type importVersions struct{ live, accepted, inherited string }

// Bind overwrite approval to every version, including deletions.
func (v importVersions) token(dst unit) string {
	return hashBytes([]byte(dst.rel + "\x00" + v.live + "\x00" + v.accepted + "\x00" + v.inherited))
}

// inheritedVersion finds the version of a unit a project uses when it has no
// copy of its own. It returns the tier that holds it, and its hash or "".
func inheritedVersion(tiers []Tier, entries map[string]acceptedEntry, u unit) (Tier, string, error) {
	for _, t := range tiers[1:] { // tiers[0] is the project's own folder
		hash := entries[key(t.Root, u)].Hash
		if t.Origin == contract.OriginBuiltin {
			var err error
			if hash, err = unitHash(t.FS, u); err != nil {
				return Tier{}, "", err
			}
		}
		if hash != "" {
			return t, hash, nil
		}
	}
	return Tier{}, "", nil
}

// sameDefinition compares files, but not a workflow's id: every copy gets
// its own.
func sameDefinition(a, b []contract.WorkflowFile) bool {
	return slices.EqualFunc(a, b, func(x, y contract.WorkflowFile) bool {
		if x.Path == workflowFile && y.Path == workflowFile {
			x.Content = idLine.ReplaceAllString(x.Content, "id:")
			y.Content = idLine.ReplaceAllString(y.Content, "id:")
		}
		return x == y
	})
}

func openImportRoot(dir string) (*os.Root, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, invalidImport("expected a project .minimill directory")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(info, actual) {
		root.Close()
		return nil, contract.ErrChanged
	}
	return root, nil
}

// Only expose Open so all fs helpers check the file type before reading.
type importFS struct{ root *os.Root }

func (f importFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, fs.ErrInvalid
	}
	// A symlinked folder could make two names one file, and an import would
	// then replace what it just wrote.
	for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
		info, err := f.root.Lstat(dir)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, invalidImport(dir + " in the project's .minimill isn't a real folder, so nothing can be imported into it")
		}
	}
	info, err := f.root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return nil, invalidImport("unexpected file type at " + name)
	}
	file, err := f.root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	actual, err := file.Stat()
	if err != nil || !os.SameFile(info, actual) {
		file.Close()
		return nil, contract.ErrChanged
	}
	return file, nil
}

// Import plans from scratch on each call. Applying requires the source
// versions shown in the preview and an overwrite token for each replacement.
func (r *Registry) Import(project string, req contract.ImportRequest, preview bool) (contract.ImportPreview, error) {
	r.importsMu.Lock()
	defer r.importsMu.Unlock()
	plan := importPlan{
		suffix: "builtin", overwrite: maps.Clone(req.Overwrite),
		requested: maps.Clone(req.Targets), sourceHashes: req.SourceHashes, preview: preview,
		targets: map[string]string{}, reserved: map[string]bool{},
		files: map[string][]contract.WorkflowFile{},
	}
	p, err := r.usableProject(project)
	if err != nil {
		return plan.ImportPreview, err
	}
	live := r.liveTiers(p)
	root, err := openImportRoot(live[0].Root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return plan.ImportPreview, err
	}
	if root != nil {
		defer root.Close()
		live[0].FS = importFS{root}
	} else {
		live[0].FS = &fstest.MapFS{}
	}
	plan.dest = live[0]
	plan.before = map[unit]importVersions{}
	plan.accepted, err = r.acceptedTiers(slices.Clone(live))
	if err != nil {
		return plan.ImportPreview, err
	}
	source := req.Source
	var settings contract.ProjectSettings
	if source == "builtin" {
		if r.opts.Builtin == nil {
			return plan.ImportPreview, contract.ErrNotFound
		}
		plan.source = []Tier{{Origin: contract.OriginBuiltin, FS: r.opts.Builtin, Root: "built-in"}}
	} else {
		src, err := r.usableProject(source)
		if err != nil {
			return plan.ImportPreview, err
		}
		if src.Path == p.Path {
			return plan.ImportPreview, invalidImport("choose another project")
		}
		source = src.ID
		plan.suffix = projectSuffix(src)
		plan.trim = "-" + plan.suffix
		plan.source, err = r.tiers(src)
		if err != nil {
			return plan.ImportPreview, err
		}
		settings, err = r.ProjectSettings(src.Name)
		if err != nil {
			return plan.ImportPreview, err
		}
	}
	plan.root = req.Kind + ":" + req.Name
	if req.ProjectNames {
		plan.projectNames = true
		plan.suffix = projectSuffix(p)
	}
	if req.Kind != "workflow" && req.Kind != "agent" && req.Kind != "step" {
		return plan.ImportPreview, invalidImport("choose a workflow, agent or step")
	}
	if preview && req.Name == "" {
		plan.Names, err = importNames(plan.source, req.Kind)
		for _, name := range plan.Names {
			switch req.Kind {
			case "workflow":
				plan.Workflows = append(plan.Workflows, r.importWorkflowInfo(plan.source, name, settings.Effective))
			case "agent":
				info := r.readAgentInfo(plan.source, name)
				plan.Agents = append(plan.Agents, contract.ImportAgent{
					Name: name, Description: info.Description, Model: info.Model, Problems: info.Problems,
				})
			}
		}
		return plan.ImportPreview, err
	}
	if problems := targetProblems(req.Targets); len(problems) > 0 {
		return plan.ImportPreview, problems
	}
	if err := plan.visit(req.Kind, req.Name); err != nil {
		return plan.ImportPreview, err
	}
	if len(plan.overwrite) > 0 || len(plan.requested) > 0 || (!preview && len(req.SourceHashes) != len(plan.Items)) {
		return plan.ImportPreview, contract.ErrChanged
	}
	plan.listSettings(settings.Settings)
	for i, item := range plan.Items {
		if item.ClashHash == "" {
			continue
		}
		if plan.liveUsers == nil {
			plan.liveUsers = r.importUsers(live)
			plan.acceptedUsers = r.importUsers(plan.accepted)
		}
		target := item.Name
		if _, explicit := req.Targets[item.Kind+":"+item.Name]; explicit {
			target = item.Target
		}
		k := item.Kind + ":" + target
		all := slices.Concat(plan.liveUsers[k], plan.acceptedUsers[k])
		slices.Sort(all)
		plan.Items[i].Users = slices.Compact(all)
	}
	if preview {
		if req.Kind == "workflow" {
			plan.Problems = r.importWorkflowInfo(plan.source, req.Name, settings.Effective).Problems
		} else if req.Kind == "agent" {
			plan.Problems = r.readAgentInfo(plan.source, req.Name).Problems
		}
		return plan.ImportPreview, nil
	}
	return plan.ImportPreview, r.applyImport(p, &plan, source, root)
}

func (r *Registry) importWorkflowInfo(tiers []Tier, name string, settings *contract.Settings) contract.WorkflowInfo {
	set, problems := loadWorkflow(tiers, name, r.loadOptions())
	info := contract.WorkflowInfo{Name: name, Problems: problems}
	if matching := tiersWith(tiers, name); len(matching) > 0 {
		info.Source = contract.Source{Origin: matching[0].Origin, Path: folderPath(matching[0], name)}
	}
	if set != nil {
		if wf := set.Workflows[name]; wf != nil {
			info.Description = wf.Description
			info.Startable = wf.Workspace != ""
			info.Source = wf.Source
			if settings != nil {
				_, problems := resolveVars(wf, *settings, nil)
				info.Problems = append(info.Problems, problems...)
			}
		}
	}
	return info
}

var notInName = regexp.MustCompile(`[^a-z0-9_-]+`)

// projectSuffix is a project's name as the end of a definition's name, or
// its id when nothing of the name can be used.
func projectSuffix(p contract.Project) string {
	s := strings.Trim(notInName.ReplaceAllString(strings.ToLower(p.Name), "-"), "-")
	if s == "" {
		return p.ID
	}
	return s
}

func invalidImport(msg string) error { return contract.Problems{{Field: "import", Message: msg}} }

func (p *importPlan) listSettings(settings map[string]any) {
	p.Vars = map[string][]string{}
	workflows, _ := settings["workflows"].(map[string]any)
	agents, _ := settings["agents"].(map[string]any)
	for _, item := range p.Items {
		switch item.Kind {
		case "workflow":
			w, _ := workflows[item.Name].(map[string]any)
			if vars, ok := w["vars"].(map[string]any); ok {
				p.Vars[item.Name] = slices.Sorted(maps.Keys(vars))
			}
		case "agent":
			if _, ok := agents[item.Name]; ok {
				p.AgentOverrides = append(p.AgentOverrides, item.Name)
			}
		}
	}
}

// The loader records shared steps and prompts as well as children and agents.
func (r *Registry) importUsers(tiers []Tier) map[string][]string {
	users := map[string][]string{}
	seen := map[string]bool{}
	for _, t := range tiers {
		entries, _ := fs.ReadDir(t.FS, "workflows")
		for _, e := range entries {
			name := e.Name()
			if !e.IsDir() || seen[name] {
				continue
			}
			seen[name] = true
			l := newLoader(tiers, r.loadOptions())
			l.workflow(name, nil, contract.Position{})
			l.agents(l.set)
			for k := range l.set.Versions {
				if k != "workflow:"+name {
					users[k] = append(users[k], name)
				}
			}
		}
	}
	for _, names := range users {
		slices.Sort(names)
	}
	return users
}

// Read each source once. Check the bytes we actually copied against the
// accepted index, even if an editor changed a live file during the read.
func (p *importPlan) read(u unit) ([]contract.WorkflowFile, string, error) {
	for _, t := range p.source {
		if _, err := fs.Stat(t.FS, u.rel); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, "", err
		}
		files, err := importFiles(t, u)
		if err != nil {
			return nil, "", err
		}
		hash, err := importHash(u, files)
		if err != nil {
			return nil, "", err
		}
		if a, ok := t.FS.(*acceptedFS); ok && a.index[key(t.Root, u)].Hash != hash {
			return nil, "", contract.ErrChanged
		}
		return files, hash, nil
	}
	return nil, "", fmt.Errorf("%s: %w", u.rel, contract.ErrNotFound)
}

func importHash(u unit, files []contract.WorkflowFile) (string, error) {
	snapshot := fstest.MapFS{}
	for _, f := range files {
		rel := f.Path
		if u.dir {
			rel = path.Join(u.rel, rel)
		}
		snapshot[rel] = &fstest.MapFile{Data: []byte(f.Content)}
	}
	return unitHash(snapshot, u)
}

func importFiles(t Tier, u unit) ([]contract.WorkflowFile, error) {
	if u.dir {
		files, other, err := readFolder(t.FS, u.rel)
		if err != nil {
			return nil, err
		}
		// The editor only returns text. An import also carries any assets.
		for _, name := range other {
			b, err := fs.ReadFile(t.FS, path.Join(u.rel, name))
			if err != nil {
				return nil, err
			}
			files = append(files, contract.WorkflowFile{Path: name, Content: string(b)})
		}
		return files, nil
	}
	b, err := fs.ReadFile(t.FS, u.rel)
	if err != nil {
		return nil, err
	}

	return []contract.WorkflowFile{{Path: u.rel, Content: string(b)}}, nil
}

// Plan dependencies first. A renamed child can turn an otherwise identical
// parent into a clash.
func validImportName(kind, name string) bool {
	return fs.ValidPath(name) && name != "." && !strings.Contains(name, "\\") && (kind == "prompt" || agentName.MatchString(name))
}

// maxImportName keeps a name well under what file systems allow.
const maxImportName = 100

// targetProblems checks the names chosen for an import. Each problem's field
// is the kind:name it's for.
func targetProblems(targets map[string]string) contract.Problems {
	var out contract.Problems
	for _, k := range slices.Sorted(maps.Keys(targets)) {
		kind, _, _ := strings.Cut(k, ":")
		target, msg := targets[k], ""
		switch {
		case len(target) > maxImportName:
			msg = fmt.Sprintf("Use at most %d characters", maxImportName)
		case !validImportName(kind, target) && kind == "prompt":
			msg = "Use a file name, such as help.md"
		case !validImportName(kind, target):
			msg = "Use lowercase letters, digits, - and _, starting with a letter"
		case reservedDefinition(kind + ":" + target):
			msg = "Minimill uses this name. Choose another."
		}
		if msg != "" {
			out = append(out, contract.Problem{Field: k, Message: msg})
		}
	}
	return out
}

func reservedDefinition(k string) bool {
	switch k {
	case "workflow:build-connector", "workflow:check-go", "workflow:connector-test-and-fix", "agent:connector-builder", "agent:chief-of-staff", "workflow:chief-of-staff":
		return true
	}
	return false
}

func importNames(tiers []Tier, kind string) ([]string, error) {
	dir, ext := "workflows", ""
	switch kind {
	case "agent":
		dir, ext = "agents", ".md"
	case "step":
		dir, ext = "steps", ".yaml"
	}
	names := map[string]bool{}
	for _, t := range tiers {
		var candidates []string
		if accepted, ok := t.FS.(*acceptedFS); ok && kind != "workflow" {
			prefix := kind + ":" + filepath.Join(t.Root, dir) + string(filepath.Separator)
			for k := range accepted.index {
				if file, ok := strings.CutPrefix(k, prefix); ok {
					candidates = append(candidates, file)
				}
			}
		} else {
			entries, err := fs.ReadDir(t.FS, dir)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
			for _, e := range entries {
				if e.IsDir() == (kind == "workflow") {
					candidates = append(candidates, e.Name())
				}
			}
		}
		for _, file := range candidates {
			name, ok := strings.CutSuffix(file, ext)
			if !ok || !validImportName(kind, name) || reservedDefinition(kind+":"+name) {
				continue
			}
			u, _ := unitFor(kind, name)
			rel := u.rel
			if u.dir {
				rel = path.Join(rel, workflowFile)
			}
			if info, err := fs.Stat(t.FS, rel); err == nil && info.Mode().IsRegular() {
				names[name] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(names)), nil
}

func (p *importPlan) visit(kind, name string) error {
	root := len(p.targets) == 0
	k := kind + ":" + name
	if target, ok := p.targets[k]; ok {
		if target == "" {
			return invalidImport("circular reference to " + k)
		}
		return nil
	}
	if !validImportName(kind, name) {
		return invalidImport("invalid " + k)
	}
	if reservedDefinition(k) {
		return invalidImport(k + " isn't available for import")
	}
	p.targets[k] = ""
	u, _ := unitFor(kind, name)
	expectedHash := p.sourceHashes[k]
	if !p.preview && expectedHash == "" {
		return contract.ErrChanged
	}
	files, hash, err := p.read(u)
	if err != nil {
		if !p.preview && (errors.Is(err, contract.ErrNotFound) || errors.Is(err, fs.ErrNotExist)) {
			return contract.ErrChanged
		}
		return err
	}
	if !p.preview && hash != expectedHash {
		return contract.ErrChanged
	}
	if !u.dir && !isText([]byte(files[0].Content)) {
		return invalidImport(u.rel + " isn't text")
	}
	if u.dir && (len(files) == 0 || files[0].Path != workflowFile || !isText([]byte(files[0].Content))) {
		return invalidImport("expected a workflow.yaml in " + u.rel)
	}
	if root && p.preview {
		for _, f := range files {
			if isText([]byte(f.Content)) {
				p.Files = append(p.Files, f)
			}
		}
	}
	item := contract.ImportItem{Kind: kind, Name: name, SourceHash: hash}
	if kind == "workflow" || kind == "step" {
		content, err := p.references(files[0].Content)
		if err != nil {
			return err
		}
		files[0].Content = content
	}
	return p.choose(item, files)
}

func (p *importPlan) choose(item contract.ImportItem, files []contract.WorkflowFile) error {
	kind, name := item.Kind, item.Name
	k := kind + ":" + name
	expected, overwrite := p.overwrite[k]
	delete(p.overwrite, k)
	requested, explicit := p.requested[k]
	delete(p.requested, k)
	for n := 0; ; n++ {
		target := name
		if explicit {
			target = requested
		} else if n > 0 {
			suffix := "-" + p.suffix
			if n > 1 {
				suffix += fmt.Sprintf("-%d", n)
			}
			ext := ""
			if kind == "prompt" {
				ext = path.Ext(name)
			}
			base := strings.TrimSuffix(name, ext)
			if p.projectNames {
				// implementer-acme, from acme, becomes implementer-citadel.
				for _, old := range []string{p.trim, "-" + p.suffix} {
					if b := strings.TrimSuffix(base, old); b != "" {
						base = b
					}
				}
			}
			target = base + suffix + ext
		}
		dst, _ := unitFor(kind, target)
		hash, err := unitHash(p.dest.FS, dst)
		if err != nil {
			return err
		}
		index := p.accepted[0].FS.(*acceptedFS).index
		from, inherited, err := inheritedVersion(p.accepted, index, dst)
		if err != nil {
			return err
		}
		versions := importVersions{hash, index[key(p.dest.Root, dst)].Hash, inherited}
		if overwrite && (versions.token(dst) != expected || p.reserved[dst.rel]) {
			return contract.ErrChanged
		}
		if p.reserved[dst.rel] {
			if explicit {
				return contract.Problems{{Field: k, Message: "Another " + kind + " in this import has this name. Choose another."}}
			}
			continue
		}
		out := slices.Clone(files)
		if !dst.dir {
			out[0].Path = dst.rel
		}
		if target != name {
			switch kind {
			case "agent":
				front, body, ok := frontMatter([]byte(out[0].Content))
				if !ok {
					return invalidImport("missing agent front matter")
				}
				out[0].Content = "---\n" + nameLine.ReplaceAllString(string(front), "name: "+target) + "---\n" + string(body)
			case "workflow":
				out[0].Content = nameLine.ReplaceAllString(out[0].Content, "name: "+target)
			}
		}
		// With no copy in the project, its workflows use the inherited one.
		hides := false
		if hash == "" && versions.accepted == "" && inherited != "" {
			cur, err := importFiles(from, dst)
			if err != nil {
				return err
			}
			hides = !sameDefinition(cur, out)
		}
		var old []contract.WorkflowFile
		if hash != "" {
			old, err = importFiles(p.dest, dst)
			if err != nil {
				return err
			}
		}
		if dst.dir && !slices.Equal(old, out) {
			id := filesID(old)
			if id == "" {
				id = newWorkflowID()
			}
			out[0].Content = idLine.ReplaceAllString(out[0].Content, "id: "+id)
			out = withVersion(withID(out, id))
		}
		proposed, err := importHash(dst, out)
		if err != nil {
			return err
		}
		item.Reuse = hash == proposed
		if hides || (hash != "" && !item.Reuse) || (versions.accepted != "" && versions.accepted != proposed) {
			item.Reuse = false
			if n == 0 {
				item.ClashHash = versions.token(dst)
			}
			if !overwrite {
				if !explicit {
					continue
				}
				if !p.preview {
					return contract.ErrChanged
				}
			}
		}
		// The plain name is only for a dependency that's already there.
		if p.projectNames && n == 0 && !explicit && !overwrite && (k == p.root || !item.Reuse) {
			continue
		}
		p.before[dst] = versions
		item.Target = target
		p.targets[k] = target
		p.reserved[dst.rel] = true
		p.files[dst.rel] = out
		p.Items = append(p.Items, item)
		return nil
	}
}

// Match only step fields. Inputs, action arguments and prompt text can
// contain the same keys without referring to a definition.
var importRef = regexp.MustCompile(`^\$\.(steps\[\d+\]|step)(\.branch\[\d+\])?\.(uses|agent|step|prompt_file|route\.on\[\d+\]\.run)$`)

func (p *importPlan) references(text string) (string, error) {
	f, err := parser.ParseBytes([]byte(text), parser.ParseComments)
	if err != nil {
		return "", invalidImport(err.Error())
	}
	changed := false
	for _, node := range ast.FilterFile(ast.MappingValueType, f) {
		if !importRef.MatchString(node.GetPath()) {
			continue
		}
		field := node.(*ast.MappingValueNode)
		value, ok := field.Value.(*ast.StringNode)
		if !ok {
			return "", invalidImport("expected a name at " + node.GetPath())
		}
		kind, name := keyText(field.Key), value.Value
		prefix := ""
		switch kind {
		case "uses", "run":
			kind = "workflow"
		case "prompt_file":
			prefix = "shared/"
			clean := path.Clean(name)
			if !strings.HasPrefix(clean, prefix) {
				continue
			}
			kind, name = "prompt", strings.TrimPrefix(clean, prefix)
		}
		if err := p.visit(kind, name); err != nil {
			return "", err
		}
		if target := p.targets[kind+":"+name]; target != name {
			value.Value = prefix + target
			if kind == "prompt" {
				// A prompt's name can hold YAML punctuation, which unquoted
				// could end the value and add fields to the step.
				quoted := *value.Token
				quoted.Type = token.DoubleQuoteType
				value.Token = &quoted
			}
			changed = true
		}
	}
	if changed {
		return f.String(), nil
	}
	return text, nil
}
