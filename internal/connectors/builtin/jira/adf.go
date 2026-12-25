package jira

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// adfNode is a node of the Atlassian Document Format, which Jira Cloud's v3
// API uses for rich text.
type adfNode struct {
	Type    string         `json:"type"`
	Text    string         `json:"text,omitempty"`
	Attrs   map[string]any `json:"attrs,omitempty"`
	Marks   []adfMark      `json:"marks,omitempty"`
	Content []adfNode      `json:"content,omitempty"`
}

type adfMark struct {
	Type  string         `json:"type"`
	Attrs map[string]any `json:"attrs,omitempty"`
}

// richTextToMarkdown converts a rich-text field to Markdown. v3 returns ADF;
// v2 (and Data Center) return a plain string, which is passed through.
func richTextToMarkdown(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var doc adfNode
	if err := json.Unmarshal(raw, &doc); err != nil {
		return ""
	}
	return strings.TrimSpace(adfBlocks(doc.Content, "\n\n"))
}

func adfBlocks(nodes []adfNode, sep string) string {
	parts := make([]string, 0, len(nodes))
	for _, n := range nodes {
		if s := adfBlock(n); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, sep)
}

func adfBlock(n adfNode) string {
	switch n.Type {
	case "paragraph":
		return adfInline(n.Content)
	case "heading":
		level := min(max(intAttr(n, "level", 1), 1), 6)
		return strings.Repeat("#", level) + " " + adfInline(n.Content)
	case "bulletList":
		return adfList(n.Content, func(int) string { return "- " })
	case "orderedList":
		start := intAttr(n, "order", 1)
		return adfList(n.Content, func(i int) string { return fmt.Sprintf("%d. ", start+i) })
	case "codeBlock":
		return "```" + strAttr(n, "language") + "\n" + adfPlain(n.Content) + "\n```"
	case "blockquote", "panel":
		return prefixLines(adfBlocks(n.Content, "\n\n"), "> ")
	case "rule":
		return "---"
	case "table":
		return adfTable(n)
	case "mediaSingle", "mediaGroup", "media":
		return "[attachment]"
	case "text", "hardBreak", "mention", "emoji", "inlineCard", "date", "status":
		return adfInline([]adfNode{n})
	case "blockCard", "embedCard":
		return "<" + strAttr(n, "url") + ">"
	default:
		return adfBlocks(n.Content, "\n\n")
	}
}

func adfList(items []adfNode, marker func(int) string) string {
	var lines []string
	for i, item := range items {
		m := marker(i)
		pad := strings.Repeat(" ", len(m))
		for j, l := range strings.Split(adfBlocks(item.Content, "\n"), "\n") {
			switch {
			case j == 0:
				lines = append(lines, m+l)
			case l == "":
				lines = append(lines, "")
			default:
				lines = append(lines, pad+l)
			}
		}
	}
	return strings.Join(lines, "\n")
}

func adfTable(n adfNode) string {
	var rows []string
	for i, row := range n.Content {
		cells := make([]string, 0, len(row.Content))
		for _, cell := range row.Content {
			text := strings.ReplaceAll(adfBlocks(cell.Content, " "), "\n", " ")
			cells = append(cells, strings.ReplaceAll(text, "|", `\|`))
		}
		rows = append(rows, "| "+strings.Join(cells, " | ")+" |")
		if i == 0 {
			seps := make([]string, len(cells))
			for k := range seps {
				seps[k] = "---"
			}
			rows = append(rows, "| "+strings.Join(seps, " | ")+" |")
		}
	}
	return strings.Join(rows, "\n")
}

func adfInline(nodes []adfNode) string {
	var b strings.Builder
	for _, n := range nodes {
		switch n.Type {
		case "text":
			b.WriteString(applyMarks(n.Text, n.Marks))
		case "hardBreak":
			b.WriteString("\n")
		case "mention":
			b.WriteString(strAttr(n, "text"))
		case "emoji":
			if t := strAttr(n, "text"); t != "" {
				b.WriteString(t)
			} else {
				b.WriteString(strAttr(n, "shortName"))
			}
		case "inlineCard":
			b.WriteString("<" + strAttr(n, "url") + ">")
		case "date":
			b.WriteString(formatDate(strAttr(n, "timestamp")))
		case "status":
			b.WriteString("[" + strAttr(n, "text") + "]")
		default:
			b.WriteString(adfInline(n.Content))
		}
	}
	return b.String()
}

func applyMarks(text string, marks []adfMark) string {
	var link string
	var strong, em, strike, code bool
	for _, m := range marks {
		switch m.Type {
		case "code":
			code = true
		case "strong":
			strong = true
		case "em":
			em = true
		case "strike":
			strike = true
		case "link":
			if href, ok := m.Attrs["href"].(string); ok {
				link = href
			}
		}
	}
	if code {
		text = "`" + text + "`"
	}
	if em {
		text = "_" + text + "_"
	}
	if strong {
		text = "**" + text + "**"
	}
	if strike {
		text = "~~" + text + "~~"
	}
	if link != "" {
		text = "[" + text + "](" + link + ")"
	}
	return text
}

func adfPlain(nodes []adfNode) string {
	var b strings.Builder
	for _, n := range nodes {
		if n.Type == "hardBreak" {
			b.WriteString("\n")
		}
		b.WriteString(n.Text)
		b.WriteString(adfPlain(n.Content))
	}
	return b.String()
}

func prefixLines(s, prefix string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(prefix+l, " ")
	}
	return strings.Join(lines, "\n")
}

func strAttr(n adfNode, key string) string {
	switch v := n.Attrs[key].(type) {
	case string:
		return v
	case float64:
		return fmt.Sprint(int64(v))
	}
	return ""
}

func intAttr(n adfNode, key string, def int) int {
	if v, ok := n.Attrs[key].(float64); ok {
		return int(v)
	}
	return def
}

func formatDate(ms string) string {
	var v int64
	if _, err := fmt.Sscan(ms, &v); err != nil {
		return ms
	}
	return time.UnixMilli(v).UTC().Format("2006-01-02")
}
