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
	rest = strings.ReplaceAll(rest, "`", "") // Markdown quoting, on engines without grammars
	switch f.Name {
	case "prune":
		return strings.Join(append(lines[:n-1:n-1], lines[n:]...), "\n"), nil
	case "line":
		indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		lines[n-1] = indent + strings.TrimSpace(rest)
	case "char", "span":
		old, repl, ok := strings.Cut(rest, " => ")
		if !ok || old == "" {
			return "", fmt.Errorf("write LINE|OLD => NEW")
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
