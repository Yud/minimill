// Package docs holds the guides built into the binary, with the files that
// come with them. A topic is
// one guide, such as connectors; its files are the schemas from
// connectorsdk/schema, and the interfaces, made from the code. Minimill
// serves them with the docs MCP tool, `minimill docs` and GET /api/docs.
package docs

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"github.com/Yud/minimill/connectorsdk/schema"
	"github.com/Yud/minimill/internal/contracts/connector"
)

//go:embed *.md
var guides embed.FS

//go:embed changelog.yaml
var changelogFS embed.FS

// Connectors is the topic of the connector guide.
const Connectors = "connectors"

// Formats is the topic of the file formats guide. Its one file is the
// changelog, which the config loader reads too.
const Formats = "formats"

// Changelog is the format changelog's file name.
const Changelog = "changelog.yaml"

// ChangelogData returns the format changelog, as YAML.
func ChangelogData() []byte {
	b, _ := changelogFS.ReadFile(Changelog)
	return b
}

// Interfaces is the connector guide's file with the interfaces a connector
// can implement: their operations and events, with their schemas.
const Interfaces = "interfaces.json"

// topics are each topic's embedded files, besides its guide.
var topics = map[string]fs.FS{Connectors: schema.FS(), Formats: changelogFS}

// generated are each topic's files that are made from the code, by name,
// so they can't differ from what Minimill checks.
var generated = map[string]map[string]func() ([]byte, error){Connectors: {Interfaces: interfaces}}

func interfaces() ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err := enc.Encode(connector.Interfaces)
	return b.Bytes(), err
}

// Topics lists the topics.
func Topics() []string {
	var ts []string
	for t := range topics {
		ts = append(ts, t)
	}
	sort.Strings(ts)
	return ts
}

// Files lists a topic's files, besides its guide.
func Files(topic string) []string {
	f, ok := topics[topic]
	if !ok {
		return nil
	}
	names, _ := fs.Glob(f, "*")
	for name := range generated[topic] {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Read returns a topic's guide, in Markdown, or one of its files when file
// isn't empty. An unknown topic or file is an error that is
// fs.ErrNotExist and says what there is.
func Read(topic, file string) ([]byte, error) {
	f, ok := topics[topic]
	if !ok {
		return nil, notFound(fmt.Sprintf("no docs on %q: the topics are %s", topic, strings.Join(Topics(), ", ")))
	}
	if file == "" {
		return fs.ReadFile(guides, topic+".md")
	}
	if gen, ok := generated[topic][file]; ok {
		return gen()
	}
	b, err := fs.ReadFile(f, file)
	if err != nil || strings.Contains(file, "/") {
		return nil, notFound(fmt.Sprintf("no file %q in the %s docs: there are %s", file, topic, strings.Join(Files(topic), ", ")))
	}
	return b, nil
}

// notFound is an unknown topic or file: it says what there is, and it is
// fs.ErrNotExist.
type notFound string

func (e notFound) Error() string        { return string(e) }
func (e notFound) Is(target error) bool { return target == fs.ErrNotExist }
