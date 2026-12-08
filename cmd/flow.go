package cmd

import (
	"fmt"
	"io"
	"strings"
)

// flow lays streamed text out in the terminal's width: lines break between
// words, never inside one (unless a word is wider than the line), and the
// whitespace at the start of a line is kept, so code stays indented. It
// returns what to write; it does not write. A word is held until it is
// complete, because where it fits is only known then.
type flow struct {
	width  int // columns available
	indent int // columns of indentation after every line break
	col    int // current column, 0 at the start of a line
	lead   bool
	word   []rune
	wordW  int
	spaces int // spaces between the last word and the next, not yet written
}

func newFlow(width, indent int) *flow {
	if width < 10 {
		width = 10
	}
	if indent > width/2 {
		indent = 0
	}
	return &flow{width: width, indent: indent, lead: true}
}

// midLine reports whether something is written on the current line, or held
// to be written.
func (f *flow) midLine() bool { return f.col > 0 || len(f.word) > 0 }

// Write lays out a piece of text.
func (f *flow) Write(text string) string {
	var out strings.Builder
	for _, r := range text {
		switch r {
		case '\r':
		case '\n':
			f.flushWord(&out)
			f.newline(&out)
		case ' ', '\t':
			f.flushWord(&out)
			n := 1
			if r == '\t' {
				n = 4
			}
			if f.lead {
				// Indentation is part of the text: write it now.
				for i := 0; i < n && f.col < f.width-1; i++ {
					out.WriteByte(' ')
					f.col++
				}
			} else {
				f.spaces += n
			}
		default:
			w := runeWidth(r)
			if len(f.word) > 0 && f.wordW+w > f.width-f.indent {
				f.flushWord(&out) // a word wider than a line: break it
			}
			f.word = append(f.word, r)
			f.wordW += w
		}
	}
	return out.String()
}

// Flush writes the word held back; trailing spaces are dropped.
func (f *flow) Flush() string {
	var out strings.Builder
	f.flushWord(&out)
	f.spaces = 0
	return out.String()
}

func (f *flow) newline(out *strings.Builder) {
	out.WriteString("\r\n")
	f.col, f.spaces, f.lead = 0, 0, true
	if f.indent > 0 {
		out.WriteString(strings.Repeat(" ", f.indent))
		f.col = f.indent
	}
}

func (f *flow) flushWord(out *strings.Builder) {
	if len(f.word) == 0 {
		return
	}
	if !f.lead && f.col+f.spaces+f.wordW > f.width {
		f.newline(out)
	} else if f.spaces > 0 {
		out.WriteString(strings.Repeat(" ", f.spaces))
		f.col += f.spaces
	}
	f.spaces, f.lead = 0, false
	out.WriteString(string(f.word))
	f.col = min(f.col+f.wordW, f.width)
	f.word, f.wordW = f.word[:0], 0
}

// displayWidth is the number of terminal columns s takes.
func displayWidth(s string) int {
	w := 0
	for _, r := range s {
		w += runeWidth(r)
	}
	return w
}

// truncateWidth cuts s to at most w columns.
func truncateWidth(s string, w int) string {
	if w <= 0 {
		return ""
	}
	used := 0
	for i, r := range s {
		rw := runeWidth(r)
		if used+rw > w {
			return s[:i]
		}
		used += rw
	}
	return s
}

// wrapWords lays text out in lines of at most width columns, continuation
// lines indented by indent.
func wrapWords(text string, width, indent int) []string {
	f := newFlow(width, indent)
	return strings.Split(f.Write(text)+f.Flush(), "\r\n")
}

// printTable writes two columns; descriptions too long for the line
// continue under their column (or under a small indent when the terminal is
// narrow).
func printTable(w io.Writer, rows [][2]string) {
	keyW := 0
	for _, r := range rows {
		keyW = max(keyW, displayWidth(r[0]))
	}
	width := getTerminalWidth()
	col := keyW + 4
	if width-col < 24 {
		for _, r := range rows {
			fmt.Fprintln(w, "  "+r[0])
			for _, l := range wrapWords("      "+r[1], width, 6) {
				fmt.Fprintln(w, l)
			}
		}
		return
	}
	for _, r := range rows {
		line := "  " + r[0] + strings.Repeat(" ", col-2-displayWidth(r[0])) + r[1]
		for _, l := range wrapWords(line, width, col) {
			fmt.Fprintln(w, l)
		}
	}
}
