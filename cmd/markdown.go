package cmd

import "strings"

// Markdown bold in the model's answers is shown as bold, not as **…**.
//
// The markers are turned into two invisible control characters before the
// text is laid out (they take no column, so lines break at the right
// width), and into the terminal's bold when a line is drawn. Inside code
// (between backticks, fences included) ** is left alone: a**b stays.

const (
	boldOn  = '\x01'
	boldOff = '\x02'
)

// mdBold converts ** markers as text streams in; a lone * at the end of a
// piece waits for the next one, since it may be half of a marker.
type mdBold struct {
	held   bool // a * waiting for the next piece
	bold   bool // inside **…**
	inCode bool // inside `…` (a ``` fence toggles three times: same result)
}

func (m *mdBold) Write(s string) string {
	var b strings.Builder
	for _, r := range s {
		if m.held {
			m.held = false
			if r == '*' {
				if m.bold {
					b.WriteRune(boldOff)
				} else {
					b.WriteRune(boldOn)
				}
				m.bold = !m.bold
				continue
			}
			b.WriteByte('*')
		}
		switch {
		case r == '`':
			m.inCode = !m.inCode
		case r == '*' && !m.inCode:
			m.held = true
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Flush ends the text: a held * is written as it is.
func (m *mdBold) Flush() string {
	out := ""
	if m.held {
		out = "*"
	}
	*m = mdBold{}
	return out
}

// renderBold draws the bold marks of one line as terminal styles. open says
// whether bold runs into the line from the one before, and is updated.
// kind 1 (reasoning) is dim: leaving bold must not leave dim too.
func renderBold(line string, open *bool, kind int) string {
	if !strings.ContainsAny(line, string([]rune{boldOn, boldOff})) {
		if *open {
			return "\033[1m" + line
		}
		return line
	}
	off := "\033[22m"
	if kind == 1 {
		off = "\033[22;2m"
	}
	var b strings.Builder
	if *open {
		b.WriteString("\033[1m")
	}
	for _, r := range line {
		switch r {
		case boldOn:
			b.WriteString("\033[1m")
			*open = true
		case boldOff:
			b.WriteString(off)
			*open = false
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// markdownText converts a whole text (an answer that was not streamed).
func markdownText(text string) string {
	var m mdBold
	return m.Write(text) + m.Flush()
}
