// Package autoprompt solves a problem through a loop of micro-inferences. At
// every turn the model first names, in a few tokens, how to look at the
// problem (a cognitive strategy) and how to write the solution (a form); the
// harness turns those names into instructions and a grammar, the model writes
// one compact action, and a deterministic engine applies and checks it.
//
// See docs/AUTOPROMPT.md.
package autoprompt

import (
	"fmt"
	"strconv"
	"strings"
)

// Strategy is a cognitive strategy: a name the model can say in a token or
// two, and what the harness puts in the context when it does.
type Strategy struct{ Name, Hint string }

// Strategies is the cognitive vocabulary.
var Strategies = []Strategy{
	{"invariant", "find the property that must hold at every step, and the line that breaks it"},
	{"boundary", "try the empty, first, last and equal cases, and find the line that mishandles one"},
	{"race", "look for a schedule in which another thread runs between two steps and breaks an assumption"},
	{"symbolic", "run the code on symbols instead of values, and compare the result with the purpose"},
	{"dataflow", "follow each variable from where it is set to where it is used, and find the wrong source"},
	{"types", "check the kind of value every expression has, and the syntax around it"},
	{"constraints", "list what the purpose requires, and find the line that does not satisfy it"},
	{"decompose", "take the parts one by one, and find the one that does not do its job"},
	{"deduction", "reason back from the failure to the only line that can cause it"},
	{"regression", "ask which small slip would turn a correct program into this one"},
	{"backtrack", "drop the previous idea: the defect is on another line"},
	{"verify", "take the most suspect line and check it against a small example"},
}

// Form is a modelling strategy: how an action is written. Fewer tokens for
// the model, more work for the engine.
type Form struct {
	Name, Hint string
	grammar    string // what follows the line number
}

// Forms is the modelling vocabulary.
var Forms = []Form{
	{"char", "replace one character: LINE|OLD|NEW, where OLD is a short piece of that line and NEW is the same piece with one character changed", `"|" piece "|" piece "|"?`},
	{"span", "replace a piece of a line: LINE|OLD|NEW, where OLD is copied from that line", `"|" piece "|" piece "|"?`},
	{"line", "rewrite one line: LINE|NEW LINE, without indentation", `"|" text`},
	{"prune", "delete one line: LINE", ``},
}

func findStrategy(name string) (Strategy, bool) {
	for _, s := range Strategies {
		if s.Name == name {
			return s, true
		}
	}
	return Strategy{}, false
}

func findForm(name string) (Form, bool) {
	for _, f := range Forms {
		if f.Name == name {
			return f, true
		}
	}
	return Form{}, false
}

// actionGrammar accepts one action of the form on a program of n lines. With
// noQuotes the text has no backticks: models like to quote code with them,
// and they are never part of a Python 3 program.
func (f Form) actionGrammar(n int, noQuotes bool) string {
	g := "root ::= num"
	if f.grammar != "" {
		// A piece has no single bar, the separator: the edit ends where the
		// second piece does. A closing bar is allowed, because models write
		// one: forbidden, it came out as a double bar inside the edit.
		class := `[^\n]`
		if noQuotes {
			class = "[^\\n`]"
		}
		g += " " + f.grammar + "\ntext ::= " + class + "+\npiece ::= (" + strings.Replace(class, "]", "|]", 1) + " | \"||\")+"
	}
	// A long program needs no list of its lines: Apply checks the number.
	num := "[1-9]" + strings.Repeat(" [0-9]?", len(strconv.Itoa(n))-1)
	if n < 100 {
		lines := make([]string, n)
		for i := range lines {
			lines[i] = fmt.Sprintf(`"%d"`, i+1)
		}
		num = strings.Join(lines, " | ")
	}
	return g + "\nnum ::= " + num
}

// choiceGrammar accepts a strategy and a form: "invariant char".
func choiceGrammar() string {
	var s, f []string
	for _, x := range Strategies {
		s = append(s, fmt.Sprintf("%q", x.Name))
	}
	for _, x := range Forms {
		f = append(f, fmt.Sprintf("%q", x.Name))
	}
	return "root ::= look \" \" form\nlook ::= " + strings.Join(s, " | ") + "\nform ::= " + strings.Join(f, " | ")
}

// menu lists the two vocabularies for the model.
func menu() string {
	var b strings.Builder
	b.WriteString("Ways to look:\n")
	for _, s := range Strategies {
		fmt.Fprintf(&b, "%s: %s\n", s.Name, s.Hint)
	}
	b.WriteString("Forms of edit:\n")
	for _, f := range Forms {
		name, _, _ := strings.Cut(f.Hint, ":")
		fmt.Fprintf(&b, "%s: %s\n", f.Name, name)
	}
	return b.String()
}
