package lab

import (
	"context"
	"math/rand"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/francescobianco/opencola/autoprompt"
)

// The baseline without a model: try small mutations in random order until the
// tests pass. What it solves needs no intelligence, only cheap tests.

// charClasses are the characters worth exchanging for one another.
var charClasses = []string{"+-*/%<>=!|&^~", "0123456789", ":;,.()[]{}'\""}

var pyWord = regexp.MustCompile(`[A-Za-z_][A-Za-z_0-9]*`)

// charMutations lists the one-character variants of a Python program: within
// a class of characters, and among the one-letter names it uses.
func charMutations(code string) []string {
	letters := ""
	single := map[int]bool{}
	for _, at := range pyWord.FindAllStringIndex(code, -1) {
		if at[1]-at[0] == 1 {
			single[at[0]] = true
			if c := code[at[0]:at[1]]; !strings.Contains(letters, c) {
				letters += c
			}
		}
	}
	var out []string
	for i := range len(code) {
		class := ""
		if single[i] {
			class = letters
		}
		for _, c := range charClasses {
			if strings.IndexByte(c, code[i]) >= 0 {
				class = c
			}
		}
		for j := range len(class) {
			if class[j] != code[i] {
				out = append(out, code[:i]+class[j:j+1]+code[i+1:])
			}
		}
	}
	return out
}

// repairs lists the one-token repairs of a Go file: the mutations that made
// the defects, and their inverses.
func repairs(src string) []string {
	var out []string
	for _, m := range mutants([]byte(src)) {
		out = append(out, m.apply(src))
		if n, err := strconv.Atoi(m.old); err == nil && n > 0 {
			m.new = strconv.Itoa(n - 1)
			out = append(out, m.apply(src))
		}
		switch m.old {
		case "<":
			m.new = "<="
			out = append(out, m.apply(src))
		case ">":
			m.new = ">="
			out = append(out, m.apply(src))
		}
	}
	return out
}

// enumerate tests the candidates in random order, workers at a time, and
// stops at the first that passes. Tests counts those up to the one that
// passed, as if they had run one by one.
func enumerate(ctx context.Context, candidates []string, seed int64, workers int, check func(context.Context, string) (bool, error)) (autoprompt.Result, error) {
	rand.New(rand.NewSource(seed)).Shuffle(len(candidates), func(i, j int) {
		candidates[i], candidates[j] = candidates[j], candidates[i]
	})
	var res autoprompt.Result
	start := time.Now()
	for i := 0; i < len(candidates) && !res.Solved; i += workers {
		batch := candidates[i:min(i+workers, len(candidates))]
		oks, errs := make([]bool, len(batch)), make([]error, len(batch))
		var wg sync.WaitGroup
		for k, c := range batch {
			wg.Add(1)
			go func() {
				defer wg.Done()
				oks[k], errs[k] = check(ctx, c)
			}()
		}
		wg.Wait()
		for k := range batch {
			if errs[k] != nil {
				return res, errs[k]
			}
			res.Cost.Tests++
			if oks[k] {
				res.Solved, res.Code = true, batch[k]
				break
			}
		}
	}
	res.Cost.CheckS = time.Since(start).Seconds()
	return res, nil
}
