package discord

import (
	"strings"
	"unicode"
	"unicode/utf16"

	"golang.org/x/text/width"

	"github.com/hedeqiang/crewbase/internal/textutil"
)

// Discord embeds render Markdown prose but not pipe tables. Use a fixed
// width block for compact data and labelled rows for wider comparisons.
func renderTables(body string) string {
	tables := textutil.MarkdownTables(body)
	if len(tables) == 0 {
		return body
	}
	r := []rune(body)
	var out strings.Builder
	start := 0
	spare := 4000 - len(utf16.Encode(r))
	for _, table := range tables {
		out.WriteString(string(r[start:table.Start]))
		raw, newline := strings.CutSuffix(string(r[table.Start:table.End]), "\n")
		formatted := discordTable(raw)
		// Padding and repeated labels must never displace later rows or prose.
		extra := len(utf16.Encode([]rune(formatted))) - len(utf16.Encode([]rune(raw)))
		if extra > spare && !strings.Contains(raw, "```") {
			formatted, extra = fence(raw), 8
		}
		if extra > spare {
			formatted, extra = raw, 0
		}
		out.WriteString(formatted)
		spare -= extra
		if newline {
			out.WriteByte('\n')
		}
		start = table.End
	}
	out.WriteString(string(r[start:]))
	return out.String()
}

func fence(s string) string { return "```\n" + s + "\n```" }

func discordTable(raw string) string {
	if strings.Contains(raw, "```") {
		return raw
	}
	// Keep escaped pipes and irregular rows intact.
	if strings.Contains(raw, `\|`) {
		return fence(raw)
	}
	var rows [][]string
	var widths []int
	for i, line := range strings.Split(raw, "\n") {
		if i == 1 { // Markdown alignment row
			continue
		}
		line = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(line), "|"), "|")
		cells := strings.Split(line, "|")
		if i == 0 {
			widths = make([]int, len(cells))
		}
		if len(cells) != len(widths) {
			return fence(raw)
		}
		for j, cell := range cells {
			cell = strings.TrimSpace(cell)
			if len(cell) > 4 && strings.HasPrefix(cell, "**") && strings.HasSuffix(cell, "**") {
				cell = cell[2 : len(cell)-2]
			}
			cells[j] = cell
			widths[j] = max(widths[j], displayWidth(cell))
		}
		rows = append(rows, cells)
	}
	cols := 2 * (len(widths) - 1)
	for _, w := range widths {
		cols += w
	}
	var lines []string
	// Inline code needs normal Markdown context to remain readable.
	wide := (cols > 64 || strings.Contains(raw, "`")) && len(rows) > 1
	for i, row := range rows {
		if wide {
			if i > 0 {
				var fields []string
				for j, cell := range row {
					fields = append(fields, rows[0][j]+" "+cell)
				}
				lines = append(lines, "• "+strings.Join(fields, " · "))
			}
			continue
		}
		for j := 0; j < len(row)-1; j++ {
			row[j] += strings.Repeat(" ", widths[j]-displayWidth(row[j]))
		}
		lines = append(lines, strings.Join(row, "  "))
	}
	if wide {
		return strings.Join(lines, "\n")
	}
	return fence(strings.Join(lines, "\n"))
}

func displayWidth(s string) int {
	n := 0
	for _, r := range s {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		n++
		switch width.LookupRune(r).Kind() {
		case width.EastAsianWide, width.EastAsianFullwidth:
			n++
		}
	}
	return n
}
