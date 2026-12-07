package tools

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// Symbol is a definition found in a source file.
type Symbol struct {
	Name  string
	Kind  string
	Start int // first line, 1-based
	End   int // last line, inclusive
}

type symbolRule struct {
	re   *regexp.Regexp
	kind string
}

var (
	braceRules = []symbolRule{
		{regexp.MustCompile(`^func\s+(?:\([^)]*\)\s*)?([A-Za-z_]\w*)`), "func"},
		{regexp.MustCompile(`^type\s+([A-Za-z_]\w*)`), "type"},
		{regexp.MustCompile(`^\s*(?:export\s+)?(?:async\s+)?function\s*\*?\s*([A-Za-z_$][\w$]*)`), "function"},
		{regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:abstract\s+)?class\s+([A-Za-z_$][\w$]*)`), "class"},
		{regexp.MustCompile(`^\s*(?:export\s+)?(?:const|let|var)\s+([A-Za-z_$][\w$]*)\s*=\s*(?:async\s*)?(?:\([^)]*\)|[A-Za-z_$][\w$]*)\s*=>`), "function"},
		{regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?(?:async\s+)?fn\s+([A-Za-z_]\w*)`), "fn"},
		{regexp.MustCompile(`^\s*(?:pub\s+)?(?:struct|enum|trait|impl)\s+([A-Za-z_]\w*)`), "type"},
	}
	// cMethodRule recognizes methods and functions of C-like languages
	// (return type, name, parameters); too loose for Go or JavaScript.
	cMethodRule = symbolRule{regexp.MustCompile(`^\s*(?:public|private|protected|static|\s)*[\w<>\[\],\s]+\s+([A-Za-z_]\w*)\s*\([^;]*\)\s*\{?\s*$`), "method"}
	pythonRules = []symbolRule{
		{regexp.MustCompile(`^\s*(?:async\s+)?def\s+([A-Za-z_]\w*)`), "def"},
		{regexp.MustCompile(`^\s*class\s+([A-Za-z_]\w*)`), "class"},
	}
	prologHead = regexp.MustCompile(`^([a-z]\w*)\s*(\(|:-|-->|\.)`)
	shellRule  = regexp.MustCompile(`^\s*(?:function\s+)?([A-Za-z_][\w-]*)\s*\(\)\s*\{?`)
)

// Outline finds the definitions of a source file. Prolog predicates are
// grouped by name/arity over consecutive clauses.
func Outline(path, content string) []Symbol {
	lines := strings.Split(content, "\n")
	switch strings.ToLower(filepath.Ext(path)) {
	case ".py":
		return indentSymbols(lines, pythonRules)
	case ".pl", ".pro", ".prolog":
		return prologSymbols(lines)
	case ".sh", ".bash", ".zsh":
		return braceSymbols(lines, []symbolRule{{shellRule, "function"}})
	case ".go", ".js", ".mjs", ".ts", ".tsx", ".jsx", ".rs", ".swift":
		return braceSymbols(lines, braceRules)
	case ".java", ".c", ".h", ".cc", ".cpp", ".cs", ".kt", ".php":
		return braceSymbols(lines, append(append([]symbolRule{}, braceRules...), cMethodRule))
	}
	return nil
}

func braceSymbols(lines []string, rules []symbolRule) []Symbol {
	var out []Symbol
	for i := 0; i < len(lines); i++ {
		for _, r := range rules {
			m := r.re.FindStringSubmatch(lines[i])
			if m == nil || isKeyword(m[1]) {
				continue
			}
			end := braceEnd(lines, i)
			out = append(out, Symbol{Name: m[1], Kind: r.kind, Start: i + 1, End: end + 1})
			break
		}
	}
	return out
}

func isKeyword(s string) bool {
	switch s {
	case "if", "for", "while", "switch", "return", "else", "catch", "new", "do", "func", "defer", "go", "sizeof":
		return true
	}
	return false
}

// braceEnd finds the line that closes the block opened at or after start.
// Strings and comments are not parsed: good enough to bound a definition.
func braceEnd(lines []string, start int) int {
	depth, opened := 0, false
	for i := start; i < len(lines) && i < start+2000; i++ {
		for _, c := range lines[i] {
			switch c {
			case '{':
				depth++
				opened = true
			case '}':
				depth--
			}
		}
		if opened && depth <= 0 {
			return i
		}
		if !opened && i > start+3 { // a declaration without a body
			return start
		}
	}
	if !opened {
		return start
	}
	return min(len(lines)-1, start+2000)
}

func indentSymbols(lines []string, rules []symbolRule) []Symbol {
	var out []Symbol
	for i, line := range lines {
		for _, r := range rules {
			m := r.re.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			indent := len(line) - len(strings.TrimLeft(line, " \t"))
			end := i
			for j := i + 1; j < len(lines); j++ {
				t := strings.TrimSpace(lines[j])
				if t == "" {
					continue
				}
				if len(lines[j])-len(strings.TrimLeft(lines[j], " \t")) <= indent {
					break
				}
				end = j
			}
			out = append(out, Symbol{Name: m[1], Kind: r.kind, Start: i + 1, End: end + 1})
			break
		}
	}
	return out
}

func prologSymbols(lines []string) []Symbol {
	var out []Symbol
	var cur *Symbol
	for i, line := range lines {
		m := prologHead.FindStringSubmatch(line)
		if m == nil {
			if cur != nil && strings.TrimSpace(line) != "" && !strings.HasPrefix(strings.TrimSpace(line), "%") {
				cur.End = i + 1 // a clause body continues
			}
			continue
		}
		name := m[1] + "/" + fmt.Sprint(prologArity(line[len(m[1]):]))
		if cur != nil && cur.Name == name {
			cur.End = i + 1
			continue
		}
		out = append(out, Symbol{Name: name, Kind: "predicate", Start: i + 1, End: i + 1})
		cur = &out[len(out)-1]
	}
	return out
}

// prologArity counts the top-level arguments of a clause head.
func prologArity(rest string) int {
	rest = strings.TrimSpace(rest)
	if !strings.HasPrefix(rest, "(") {
		return 0
	}
	depth, n := 0, 1
	for _, c := range rest {
		switch c {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
			if depth == 0 {
				return n
			}
		case ',':
			if depth == 1 {
				n++
			}
		}
	}
	return n
}

// findSymbol returns the definitions matching name ("parse", "Agent.Run"
// matches Run, Prolog "ngram" or "ngram/4").
func findSymbol(symbols []Symbol, name string) []Symbol {
	name = strings.TrimSpace(name)
	if i := strings.LastIndex(name, "."); i >= 0 && !strings.Contains(name, "/") {
		name = name[i+1:]
	}
	var out []Symbol
	for _, s := range symbols {
		base, _, _ := strings.Cut(s.Name, "/")
		if s.Name == name || base == name {
			out = append(out, s)
		}
	}
	return out
}

func formatOutline(symbols []Symbol, max int) string {
	var b strings.Builder
	for i, s := range symbols {
		if i == max {
			fmt.Fprintf(&b, "… and %d more definitions\n", len(symbols)-max)
			break
		}
		fmt.Fprintf(&b, "  %5d-%-5d %-9s %s\n", s.Start, s.End, s.Kind, s.Name)
	}
	return strings.TrimRight(b.String(), "\n")
}
