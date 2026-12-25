package core_test

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/Yud/minimill/internal/contracts/store"
)

// Files created.

const filesWorkflow = `name: files
workspace: { source: new_branch }
steps:
  - id: report
    shell: |
      mkdir -p out
      printf '\211PNG\r\n\032\n0000' > out/shot.png
      printf 'a,b\n1,2\n' > out/eval.csv
      printf '# Notes\n' > out/notes.md
      printf '<html><script>x</script></html>' > page.html
    creates:
      - { title: "Screenshot", file: out/shot.png }
      - { title: "Eval results", file: out/eval.csv }
      - { title: "Notes", file: "out/{{ 'notes' }}.md" }
      - { title: "Page", file: page.html }
  - id: pick
    branch:
      - when: "true"
        shell: printf 'one' > a.txt
        creates: [{ title: "From the case {{ steps.pick.output.exit_code }}", file: a.txt }]
`

const outsideWorkflow = `name: outside
workspace: { source: new_branch }
steps:
  - id: link
    shell: ln -s /etc/hosts hosts.txt
    creates: [{ title: Hosts, file: hosts.txt }]
`

const bigWorkflow = `name: big
workspace: { source: new_branch }
steps:
  - id: big
    shell: dd if=/dev/zero of=big.bin bs=1 count=0 seek=210000000 2>/dev/null
    creates: [{ title: Big, file: big.bin }]
`

const bothWorkflow = `name: both
workspace: { source: new_branch }
steps:
  - id: both
    shell: touch a.txt
    creates: "{{ [{'title': 'A', 'url': 'https://example.com', 'file': 'a.txt'}] }}"
`

func (e *env) files(run string) []store.File {
	e.t.Helper()
	fs, err := e.st.ReadModel().Files(context.Background(), []store.RunID{store.RunID(run)})
	if err != nil {
		e.t.Fatal(err)
	}
	return fs
}

func TestFilesCreated(t *testing.T) {
	t.Parallel()
	e := newEnv(t, map[string]string{
		"work/app/.minimill/workflows/files/workflow.yaml":   filesWorkflow,
		"work/app/.minimill/workflows/outside/workflow.yaml": outsideWorkflow,
		"work/app/.minimill/workflows/big/workflow.yaml":     bigWorkflow,
		"work/app/.minimill/workflows/both/workflow.yaml":    bothWorkflow,
	})

	id := e.startRun("files", nil)
	if r := e.wait(id, store.RunSucceeded, store.RunFailed); r.Status != store.RunSucceeded {
		t.Fatalf("run: %+v\n%s", r, e.dump(id))
	}
	fs := e.files(id)
	want := []struct{ title, name, typ string }{
		{"Screenshot", "shot.png", "image/png"},
		{"Eval results", "eval.csv", "text/csv; charset=utf-8"},
		{"Notes", "notes.md", "text/markdown; charset=utf-8"},
		{"Page", "page.html", "text/html; charset=utf-8"},
		{"From the case 0", "a.txt", "text/plain; charset=utf-8"},
	}
	if len(fs) != len(want) {
		t.Fatalf("files = %+v", fs)
	}
	for i, w := range want {
		if fs[i].Title != w.title || fs[i].Name != w.name || fs[i].Type != w.typ || fs[i].Attempt != 1 {
			t.Errorf("file %d = %+v, want %+v", i, fs[i], w)
		}
	}
	if c := e.step(id, "pick.case1"); fs[4].Step != c.ID {
		t.Errorf("the case's file is on step %d, want the case's %d", fs[4].Step, c.ID)
	}
	r, err := e.st.Artifacts().OpenFile(store.RunID(id), fs[1].Step, 1, fs[1].Name)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r)
	r.Close()
	if string(b) != "a,b\n1,2\n" || fs[1].Size != int64(len(b)) {
		t.Errorf("eval.csv = %q, size %d", b, fs[1].Size)
	}

	// Each failure fails the step with the reason, and keeps no file.
	for wf, msg := range map[string]string{
		"outside": `"hosts.txt" is outside the workspace`,
		"big":     "over the limit of 200.0 MB per file",
		"both":    "url or file, not both",
	} {
		id := e.startRun(wf, nil)
		r := e.wait(id, store.RunFailed, store.RunSucceeded)
		if r.Status != store.RunFailed || !strings.Contains(r.Error, msg) {
			t.Errorf("%s: run %s, error %q, want %q", wf, r.Status, r.Error, msg)
		}
		if fs := e.files(id); len(fs) != 0 {
			t.Errorf("%s: files = %+v", wf, fs)
		}
	}
}

// TestFilesFromAgent: an agent hands over the files it chose, as one
// expression that gives the list.
func TestFilesFromAgent(t *testing.T) {
	t.Parallel()
	e := newAgentEnv(t, `
name: ship
workspace: { source: new_branch }
steps:
  - id: shots
    agent: implementer
    prompt: |
      write home.txt home screen
      call set_output {"summary":"took them","files":[{"title":"Home","file":"home.txt"}]}
    creates: "{{ steps.shots.output.files }}"
`, time.Minute)
	run := e.startRun("ship", nil)
	if r := e.wait(run, store.RunSucceeded, store.RunFailed); r.Status != store.RunSucceeded {
		t.Fatalf("run: %+v\n%s", r, e.dump(run))
	}
	if fs := e.files(run); len(fs) != 1 || fs[0].Title != "Home" || fs[0].Name != "home.txt" || fs[0].Size == 0 {
		t.Fatalf("files = %+v", fs)
	}
}
