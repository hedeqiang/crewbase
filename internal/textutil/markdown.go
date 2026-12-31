package textutil

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var markdownSyntax = regexp.MustCompile(`(?m)^ {0,3}(?:(?:#{1,6}|[-+*>]|[0-9]+[.)])[ \t]|\|.*\|)|\*\*|__|~~|\x60|\]\(|\*[^*\n]+\*`)

// HasMarkdown detects formatted replies, including tables without outer pipes.
func HasMarkdown(text string) bool {
	return markdownSyntax.MatchString(text) || len(MarkdownTables(text)) != 0
}

// MarkdownTable gives rune offsets for a pipe table, including its header
// and alignment row. Body is the start of the first data row.
type MarkdownTable struct{ Start, Body, End int }

var tableDivider = regexp.MustCompile(`^\|?[ \t]*:?-+:?([ \t]*\|[ \t]*:?-+:?)+[ \t]*\|?$`)

// MarkdownTables recognizes tables with or without outside pipes. Leave
// fenced examples alone so that splitting never inserts text into code.
func MarkdownTables(text string) []MarkdownTable {
	if !strings.Contains(text, "|") {
		return nil
	}
	var tables []MarkdownTable
	var pos, prev int
	var header, inTable bool
	var fence string
	for line := range strings.Lines(text) {
		start := pos
		pos += utf8.RuneCountInString(line)
		s := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(s, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(s, "```") || strings.HasPrefix(s, "~~~") {
			fence, header, inTable = s[:3], false, false
			continue
		}
		piped := strings.Contains(s, "|")
		switch {
		case inTable && piped:
			tables[len(tables)-1].End = pos
		case header && tableDivider.MatchString(s):
			tables = append(tables, MarkdownTable{Start: prev, Body: pos, End: pos})
			header, inTable = false, true
		default:
			prev, header, inTable = start, piped, false
		}
	}
	return tables
}
