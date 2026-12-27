package autoprompt

import (
	"fmt"
	"strconv"
	"strings"
)

// Apply carries out an action written in form f on code. Its errors are
// written for the model: they say what to do differently.
func Apply(code string, f Form, action string) (string, error) {
	num, rest, _ := strings.Cut(strings.TrimRight(action, "\r\n"), "|")
	n, err := strconv.Atoi(strings.TrimSpace(num))
	lines := strings.Split(code, "\n")
	if err != nil || n < 1 || n > len(lines) {
		return "", fmt.Errorf("%q is not a line number", num)
	}
	line := lines[n-1]
	switch f.Name {
	case "prune":
		return strings.Join(append(lines[:n-1:n-1], lines[n:]...), "\n"), nil
	case "line":
		indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		lines[n-1] = indent + strings.TrimSpace(rest)
	case "char", "span":
		old, repl, ok := splitEdit(rest)
		if !ok || old == "" {
			return "", fmt.Errorf("write LINE|OLD|NEW")
		}
		if !strings.Contains(code, old) {
			old, repl = unquote(old), unquote(repl)
		}
		// Small models copy text better than they count lines: a piece that
		// occurs once in the program says by itself where it is.
		if !strings.Contains(line, old) && strings.Count(code, old) == 1 {
			n = 1 + strings.Count(code[:strings.Index(code, old)], "\n")
			line = lines[n-1]
		}
		switch strings.Count(line, old) {
		case 0:
			return "", fmt.Errorf("line %d does not contain %q", n, old)
		case 1:
		default:
			return "", fmt.Errorf("%q occurs more than once on line %d: copy a longer piece", old, n)
		}
		if f.Name == "char" && !oneCharApart(old, repl) {
			return "", fmt.Errorf("%q and %q do not differ by exactly one replaced character", old, repl)
		}
		lines[n-1] = strings.Replace(line, old, repl, 1)
	default:
		return "", fmt.Errorf("unknown form %q", f.Name)
	}
	if lines[n-1] == line {
		return "", fmt.Errorf("the edit changes nothing")
	}
	return strings.Join(lines, "\n"), nil
}

// splitEdit reads OLD|NEW. A double bar is an operator, not a separator, and
// whatever follows a second single bar is noise. OLD => NEW is read too.
func splitEdit(s string) (old, repl string, ok bool) {
	s, _, _ = strings.Cut(s, "</think>") // some models ramble on after the edit
	var parts []string
	from := 0
	for i := 0; i < len(s); i++ {
		if s[i] != '|' {
			continue
		}
		if i+1 < len(s) && s[i+1] == '|' {
			i++
			continue
		}
		parts = append(parts, s[from:i])
		from = i + 1
	}
	parts = append(parts, s[from:])
	if len(parts) == 1 {
		return strings.Cut(s, " => ")
	}
	old, repl = parts[0], parts[1]
	if !strings.HasSuffix(old, "||") {
		repl = strings.TrimSuffix(repl, "||") // a closing bar, written twice
	}
	return old, repl, true
}

// unquote removes the backticks a model puts around code in Markdown.
func unquote(s string) string {
	if len(s) > 2 && s[0] == '`' && s[len(s)-1] == '`' {
		return s[1 : len(s)-1]
	}
	return s
}

func oneCharApart(a, b string) bool {
	x, y := []rune(a), []rune(b)
	if len(x) != len(y) {
		return false
	}
	d := 0
	for i := range x {
		if x[i] != y[i] {
			d++
		}
	}
	return d == 1
}
