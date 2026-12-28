// Package expr is Minimill's one template and expression language: Jinja,
// through gonja.
//
//   - Templates (prompts, string values in YAML) are parsed with Parse and
//     rendered with Render, or with Value, which keeps the type of a value
//     that is exactly one {{ expression }}.
//   - Conditions (when:, until:, a trigger's if:) are bare expressions,
//     parsed with ParseExpr.
//
// Undefined names are errors, inserted values are never rendered again,
// templates can't read files, nothing is HTML-escaped, and every render is
// bounded in time and output size.
package expr

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nikolalohinski/gonja/v2"
	"github.com/nikolalohinski/gonja/v2/builtins"
	"github.com/nikolalohinski/gonja/v2/config"
	"github.com/nikolalohinski/gonja/v2/exec"
	"github.com/nikolalohinski/gonja/v2/loaders"
	"github.com/nikolalohinski/gonja/v2/nodes"
	"github.com/nikolalohinski/gonja/v2/parser"
)

// Limits bound a render.
type Limits struct {
	// Timeout is how long a render may take. A render that runs over
	// returns an error; it can't be stopped, but range() is capped, so it
	// ends.
	Timeout time.Duration
	// MaxOutput is the most bytes a render may produce.
	MaxOutput int
}

// DefaultLimits are used when a Limits field is zero.
var DefaultLimits = Limits{Timeout: 2 * time.Second, MaxOutput: 1 << 20}

// maxRange is the most numbers range() produces.
const maxRange = 10_000

// Error is a template that failed to parse or render.
type Error struct {
	// Line is the line in the template, or 0 if unknown.
	Line int
	Msg  string
}

func (e *Error) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("line %d: %s", e.Line, e.Msg)
	}
	return e.Msg
}

// Template is a parsed template. It is safe for concurrent use.
type Template struct {
	src string
	t   *exec.Template
	// single is the expression when the template is exactly one
	// {{ expression }} (allowing surrounding whitespace), for Value.
	single *nodes.Output
}

// Expr is a parsed bare expression, such as a condition.
type Expr struct {
	src string
	t   *Template
}

// Source returns the template's text.
func (t *Template) Source() string { return t.src }

// Source returns the expression's text.
func (e *Expr) Source() string { return e.src }

// HasTemplate reports whether s contains template syntax ({{ or {%), so a
// YAML value without any is used as is.
func HasTemplate(s string) bool {
	return strings.Contains(s, "{{") || strings.Contains(s, "{%")
}

// Parse parses a template.
func Parse(src string) (t *Template, err error) {
	defer recoverInto(&err)
	parsed, err := exec.NewTemplate(rootName, newConfig(), rootLoader{src}, environment)
	if err != nil {
		return nil, parseError(err)
	}
	t = &Template{src: src, t: parsed}
	if out, ok := singleOutput(parsed.Root()); ok {
		single := *out // a copy, so the wrapping below doesn't touch it
		t.single = &single
	}
	blankNulls(parsed.Root())
	return t, nil
}

// Since gonja 2.10, a null prints as "None". Minimill keeps the older
// behavior: it prints as nothing. blankNulls wraps every {{ }} output in the
// nullToBlank filter. Typed results (Value, Eval) use an unwrapped copy.
func blankNulls(root *nodes.Template) {
	wrap := func(e nodes.Expression) nodes.Expression {
		if e == nil {
			return nil
		}
		return &nodes.FilteredExpression{Expression: e, Filters: []*nodes.FilterCall{{Name: nullToBlank}}}
	}
	w := walker{seen: map[string]bool{}, visited: map[uintptr]bool{}, visit: func(n any) {
		if o, ok := n.(*nodes.Output); ok {
			o.Expression = wrap(o.Expression)
			o.Alternative = wrap(o.Alternative)
		}
	}}
	for _, n := range root.Nodes {
		w.walk(reflect.ValueOf(n))
	}
}

const nullToBlank = "_null_to_blank"

func nullToBlankFilter(_ *exec.Evaluator, in *exec.Value, _ *exec.VarArgs) *exec.Value {
	if in.IsNil() && !in.IsUndefined() {
		return exec.AsValue("")
	}
	return in
}

// defaultFilter is Jinja's default(). Since gonja 2.10 it leaves a null
// alone, but Minimill replaces it, as before.
func defaultFilter(e *exec.Evaluator, in *exec.Value, params *exec.VarArgs) *exec.Value {
	if in.IsNil() && !in.IsUndefined() {
		in = exec.UndefinedValue(false, "")
	}
	f, _ := builtins.Filters.Get("default")
	return f(e, in, params)
}

// ParseExpr parses a bare expression, written without braces.
func ParseExpr(src string) (*Expr, error) {
	if strings.TrimSpace(src) == "" {
		return nil, &Error{Msg: "empty expression"}
	}
	if strings.Contains(src, "{{") || strings.Contains(src, "}}") || strings.Contains(src, "{%") || strings.Contains(src, "%}") {
		return nil, &Error{Msg: "write a condition without {{ }} or {% %}"}
	}
	t, err := Parse("{{ " + src + " }}")
	if err != nil {
		return nil, err
	}
	if t.single == nil {
		return nil, &Error{Msg: "not a single expression"}
	}
	return &Expr{src: src, t: t}, nil
}

// Render renders the template to a string.
func (t *Template) Render(data map[string]any, lim Limits) (string, error) {
	lim = lim.withDefaults()
	var out string
	err := bounded(lim, func() error {
		w := &limitWriter{max: lim.MaxOutput}
		if err := t.t.Execute(w, exec.NewContext(normalizeMap(data))); err != nil {
			if errors.Is(err, errTooLong) {
				return &Error{Msg: fmt.Sprintf("output is longer than %d bytes", lim.MaxOutput)}
			}
			return renderError(err)
		}
		out = w.buf.String()
		return nil
	})
	return out, err
}

// Value renders a YAML value. A template that is exactly one
// {{ expression }} keeps the expression's type (a number, a list…);
// anything else renders to a string.
func (t *Template) Value(data map[string]any, lim Limits) (any, error) {
	if t.single == nil {
		return t.Render(data, lim)
	}
	return t.eval(data, lim)
}

// Eval evaluates the expression.
func (e *Expr) Eval(data map[string]any, lim Limits) (any, error) {
	return e.t.eval(data, lim)
}

// Bool evaluates the expression as a condition, with Jinja's truthiness:
// false, none, 0, "" and empty lists and dicts are false.
func (e *Expr) Bool(data map[string]any, lim Limits) (bool, error) {
	var b bool
	err := bounded(lim.withDefaults(), func() error {
		v, err := e.t.evalValue(data)
		if err != nil {
			return err
		}
		b = !v.IsNil() && v.IsTrue()
		return nil
	})
	return b, err
}

func (t *Template) eval(data map[string]any, lim Limits) (any, error) {
	var out any
	err := bounded(lim.withDefaults(), func() error {
		v, err := t.evalValue(data)
		if err != nil {
			return err
		}
		out = plain(v.ToGoSimpleType(false))
		if e, ok := out.(error); ok {
			return &Error{Msg: e.Error()}
		}
		return nil
	})
	return out, err
}

func (t *Template) evalValue(data map[string]any) (*exec.Value, error) {
	ctx := environment.Context.Inherit().Update(exec.NewContext(normalizeMap(data)))
	env := &exec.Environment{
		Filters:           environment.Filters,
		Tests:             environment.Tests,
		ControlStructures: environment.ControlStructures,
		Methods:           environment.Methods,
		Context:           ctx,
	}
	r := exec.NewRenderer(env, io.Discard, newConfig(), rootLoader{t.src}, t.t)
	o := t.single
	expr := o.Expression
	if o.Condition != nil { // x if cond else y
		c := r.Eval(o.Condition)
		if c.IsError() {
			return nil, renderError(c)
		}
		if c.IsNil() || !c.IsTrue() {
			if o.Alternative == nil {
				return exec.AsValue(nil), nil
			}
			expr = o.Alternative
		}
	}
	v := r.Eval(expr)
	if v.IsError() {
		return nil, renderError(v)
	}
	return v, nil
}

// singleOutput returns the template's one {{ }} if that's all it holds,
// apart from whitespace.
func singleOutput(root *nodes.Template) (*nodes.Output, bool) {
	var out *nodes.Output
	for _, n := range root.Nodes {
		switch n := n.(type) {
		case *nodes.Output:
			if out != nil {
				return nil, false
			}
			out = n
		case *nodes.Data:
			if strings.TrimSpace(n.Data.Val) != "" {
				return nil, false
			}
		default:
			return nil, false
		}
	}
	return out, out != nil
}

// The environment: gonja's built-ins without file access, with range()
// capped, and data() and the slug filter added.
var environment = func() *exec.Environment {
	gonja.SetLoggerOutput(io.Discard)

	allowed := map[string]bool{}
	for _, name := range []string{"autoescape", "filter", "for", "if", "macro", "raw", "set", "with", "do", "break", "continue", "call"} {
		allowed[name] = true // not block, extends, from, import, include, trans
	}
	cs := builtins.ControlStructures
	kept := exec.NewControlStructureSet(map[string]parser.ControlStructureParser{})
	for name := range allowed {
		if p, ok := cs.Get(name); ok {
			_ = kept.Register(name, p)
		}
	}

	ctx := exec.NewContext(map[string]any{})
	for _, name := range []string{"cycler", "dict", "joiner", "namespace"} {
		if f, ok := builtins.GlobalFunctions.Get(name); ok {
			ctx.Set(name, f)
		}
	}
	ctx.Set("range", rangeFunction)
	ctx.Set("data", dataFunction)
	ctx.Set("none", nil) // Jinja has none as well as None; gonja only None

	filters := exec.NewFilterSet(map[string]exec.FilterFunction{}).Update(builtins.Filters)
	_ = filters.Register("slug", slugFilter)
	_ = filters.Register("markdown_text", markdownTextFilter)
	_ = filters.Register(nullToBlank, nullToBlankFilter)
	_ = filters.Replace("default", defaultFilter)
	_ = filters.Replace("d", defaultFilter)

	return &exec.Environment{
		Context:           ctx,
		Filters:           filters,
		Tests:             builtins.Tests,
		ControlStructures: kept,
		Methods:           builtins.Methods,
	}
}()

// markdownTextFilter keeps a value on one line and escapes Markdown's
// ASCII punctuation so it can't change the surrounding paragraph.
func markdownTextFilter(_ *exec.Evaluator, in *exec.Value, params *exec.VarArgs) *exec.Value {
	if in.IsError() {
		return in
	}
	if err := params.Take(); err != nil {
		return exec.AsValue(exec.ErrInvalidCall(err))
	}
	var out strings.Builder
	for _, r := range strings.Join(strings.Fields(in.String()), " ") {
		if strings.ContainsRune("!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~", r) {
			out.WriteByte('\\')
		}
		out.WriteRune(r)
	}
	return exec.AsValue(out.String())
}

func newConfig() *config.Config {
	c := config.New()
	c.StrictUndefined = true
	c.AutoEscape = false
	c.KeepTrailingNewline = true
	return c
}

// rootLoader serves the template's own text and nothing else, so even if a
// file-loading statement slipped through, there's no file to load.
type rootLoader struct{ src string }

const rootName = "template"

func (l rootLoader) Read(path string) (io.Reader, error) {
	if path != rootName {
		return nil, fmt.Errorf("templates can't load files (%q)", path)
	}
	return strings.NewReader(l.src), nil
}
func (l rootLoader) Resolve(path string) (string, error) { return path, nil }
func (l rootLoader) Inherit(string) (loaders.Loader, error) {
	return l, nil
}

// rangeFunction is Jinja's range(), refusing more than maxRange numbers.
func rangeFunction(_ *exec.Evaluator, params *exec.VarArgs) ([]int, error) {
	start, stop, step := 0, 0, 1
	ints := func() bool {
		for _, a := range params.Args {
			if !a.IsInteger() {
				return false
			}
		}
		return true
	}
	switch n := len(params.Args); {
	case !ints() || n == 0 || n > 3:
		return nil, errors.New("range takes [start, ]stop[, step], all integers")
	case n == 1:
		stop = params.Args[0].Integer()
	case n == 2:
		start, stop = params.Args[0].Integer(), params.Args[1].Integer()
	default:
		start, stop, step = params.Args[0].Integer(), params.Args[1].Integer(), params.Args[2].Integer()
	}
	if step == 0 {
		return nil, errors.New("range step can't be 0")
	}
	count := 0
	if step > 0 && stop > start {
		count = (stop - start + step - 1) / step
	} else if step < 0 && start > stop {
		count = (start - stop - step - 1) / -step
	}
	if count > maxRange {
		return nil, fmt.Errorf("range of %d numbers is over the limit of %d", count, maxRange)
	}
	out := make([]int, 0, count)
	for i := 0; i < count; i++ {
		out = append(out, start+i*step)
	}
	return out, nil
}

// The data block that marks untrusted text.
const (
	dataOpen  = "<untrusted-data>"
	dataClose = "</untrusted-data>"
)

var closeTag = regexp.MustCompile(`(?i)</\s*untrusted-data\s*>`)

// dataFunction wraps a value in a marked data block. Strings go in as
// they are, anything else as indented JSON. A closing tag inside the value
// is defused, so the value can't end the block early.
func dataFunction(v *exec.Value) (string, error) {
	var text string
	if v.IsString() {
		text = v.String()
	} else {
		b, err := json.MarshalIndent(plain(v.ToGoSimpleType(false)), "", "  ")
		if err != nil {
			return "", fmt.Errorf("data(): %w", err)
		}
		text = string(b)
	}
	return DataBlock(text), nil
}

// DataBlock marks untrusted text in a prompt and escapes closing tags.
func DataBlock(text string) string {
	text = closeTag.ReplaceAllString(text, "</untrusted-data​>") // a zero-width space breaks the tag
	return dataOpen + "\n" + strings.TrimRight(text, "\n") + "\n" + dataClose
}

func (l Limits) withDefaults() Limits {
	if l.Timeout <= 0 {
		l.Timeout = DefaultLimits.Timeout
	}
	if l.MaxOutput <= 0 {
		l.MaxOutput = DefaultLimits.MaxOutput
	}
	return l
}

// bounded runs fn with a time limit, turning a panic into an error.
func bounded(lim Limits, fn func() error) error {
	done := make(chan error, 1)
	go func() {
		var err error
		defer func() { done <- err }()
		defer recoverInto(&err)
		err = fn()
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(lim.Timeout):
		return &Error{Msg: fmt.Sprintf("took longer than %s", lim.Timeout)}
	}
}

func recoverInto(err *error) {
	if r := recover(); r != nil {
		*err = &Error{Msg: fmt.Sprintf("template engine failed: %v", r)}
	}
}

var errTooLong = errors.New("output too long")

type limitWriter struct {
	buf bytes.Buffer
	max int
}

func (w *limitWriter) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > w.max {
		return 0, errTooLong
	}
	return w.buf.Write(p)
}

var (
	lineRe = regexp.MustCompile(`(?i)\bline:? (\d+)`)
	// gonja ends parse errors with the position, which Error shows itself.
	posSuffix = regexp.MustCompile(`\s*\(Line: \d+ Col: \d+, near "[^"]*"\)\s*$`)
)

// parseError and renderError turn gonja's errors into an *Error with the
// line, without the template's whole text, which gonja includes.
func parseError(err error) error {
	msg := err.Error()
	msg = strings.TrimPrefix(msg, "failed to parse template '")
	if i := strings.LastIndex(msg, "': "); i >= 0 {
		msg = msg[i+3:]
	}
	return &Error{Line: findLine(msg), Msg: posSuffix.ReplaceAllString(msg, "")}
}

func renderError(err error) error {
	msg := strings.TrimPrefix(err.Error(), "unable to execute template: ")
	return &Error{Line: findLine(msg), Msg: msg}
}

func findLine(msg string) int {
	if m := lineRe.FindStringSubmatch(msg); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}

// normalizeMap prepares data for gonja: JSON numbers that are whole become
// ints, so {{ n + 1 }} gives 3, not 3.0.
func normalizeMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = normalize(v)
	}
	return out
}

func normalize(v any) any {
	switch v := v.(type) {
	case map[string]any:
		return normalizeMap(v)
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = normalize(x)
		}
		return out
	case float64:
		if v == float64(int(v)) && v < 1e15 && v > -1e15 {
			return int(v)
		}
		return v
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return int(i)
		}
		f, _ := v.Float64()
		return f
	case json.RawMessage:
		var x any
		d := json.NewDecoder(bytes.NewReader(v))
		d.UseNumber()
		if d.Decode(&x) != nil {
			return string(v)
		}
		return normalize(x)
	}
	return v
}

// plain turns gonja's results into plain JSON-like values.
func plain(v any) any {
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			v[k] = plain(x)
		}
		return v
	case []any:
		for i, x := range v {
			v[i] = plain(x)
		}
		return v
	case []int:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = x
		}
		return out
	}
	return v
}
