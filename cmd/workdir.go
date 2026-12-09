package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// The TUI has a current directory, as a shell does: cd moves it at once,
// also while the model works, and shell commands run there. The model's
// context belongs to a project (the git root around the directory, or the
// directory itself): it changes only when a prompt starts in another
// project. Then the conversation of the old project is saved, and the one
// of the new project is resumed if there is one; going back resumes the
// old one. So one OpenCola can move between projects without mixing them,
// and moving around never interrupts the work in progress.

// projectRoot is the project a directory belongs to: the nearest directory
// up the tree holding .git, not above the home directory; else dir itself.
func projectRoot(dir string) string {
	home, _ := os.UserHomeDir()
	for d := dir; ; {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return d
		}
		parent := filepath.Dir(d)
		if parent == d || d == home {
			return dir
		}
		d = parent
	}
}

// resolveDir turns a cd argument into a directory, relative to cwd; prev
// is the directory "cd -" goes back to.
func resolveDir(arg, cwd, prev string) (string, error) {
	arg = strings.Trim(strings.TrimSpace(arg), `"'`)
	home, _ := os.UserHomeDir()
	switch {
	case arg == "" || arg == "~":
		arg = home
	case arg == "-":
		if prev == "" {
			return "", fmt.Errorf("cd -: no previous directory")
		}
		arg = prev
	case strings.HasPrefix(arg, "~/"):
		arg = filepath.Join(home, arg[2:])
	case !filepath.IsAbs(arg):
		arg = filepath.Join(cwd, arg)
	}
	arg = filepath.Clean(arg)
	info, err := os.Stat(arg)
	if err != nil {
		return "", fmt.Errorf("cd: %s: no such directory", arg)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("cd: %s: not a directory", arg)
	}
	return arg, nil
}

// cdArgument tells whether a line is a cd command, and returns its
// argument.
func cdArgument(line string) (string, bool) {
	line = strings.TrimSpace(line)
	if line == "cd" {
		return "", true
	}
	if strings.HasPrefix(line, "cd ") && !strings.ContainsAny(line, ";&|") {
		return strings.TrimSpace(line[3:]), true
	}
	return "", false
}

// prettyPath writes a path with ~ for the home directory.
func prettyPath(p string) string {
	home, _ := os.UserHomeDir()
	if home != "" && (p == home || strings.HasPrefix(p, home+string(filepath.Separator))) {
		return "~" + p[len(home):]
	}
	return p
}

// changeDir is cd: it moves the TUI's directory and says where it is,
// and whether the next prompt will work in another project.
func (t *TUI) changeDir(arg string) {
	t.dirMu.Lock()
	cwd, prev := t.cwd, t.prevDir
	t.dirMu.Unlock()
	dir, err := resolveDir(arg, cwd, prev)
	if err != nil {
		t.event("fail", err.Error())
		return
	}
	t.dirMu.Lock()
	if dir != t.cwd {
		t.prevDir, t.cwd = t.cwd, dir
	}
	project := t.project
	t.dirMu.Unlock()
	msg := prettyPath(dir)
	if root := projectRoot(dir); root != project {
		msg += fmt.Sprintf(" · project %s: its context starts with the next prompt", filepath.Base(root))
	}
	t.eventMarked("path", msg, prettyPath(dir))
	t.renderStatusBar()
}

// workDir is the TUI's current directory.
func (t *TUI) workDir() string {
	t.dirMu.Lock()
	defer t.dirMu.Unlock()
	return t.cwd
}

// enterProject makes dir's project the context of the next run: when it is
// another project, the conversation so far is saved and the new project's
// last one is resumed (or a new one starts). It returns a note for the
// model when the user is in a subdirectory of the project.
func (t *TUI) enterProject(dir string) string {
	root := projectRoot(dir)
	t.dirMu.Lock()
	old := t.project
	t.dirMu.Unlock()
	if root != old {
		t.saveSession(false)
		t.transcript.Close(nil)
		t.transcript = nil
		if err := os.Chdir(root); err != nil {
			t.event("fail", err.Error())
			return ""
		}
		t.dirMu.Lock()
		t.project, t.promptDir = root, root
		t.dirMu.Unlock()
		t.ag.Reset()
		t.persist = newPersisterIn(root)
		// Commands run in the old project are not this one's business.
		var keep []shellNote
		for _, n := range t.shellNotes {
			if projectRoot(n.dir) == root {
				keep = append(keep, n)
			}
		}
		t.shellNotes = keep
		msg := "context: " + prettyPath(root)
		if prov := t.ag.Provider(); prov != nil {
			if snap, _, err := t.persist.resume(t.ag, prov); err == nil {
				msg += fmt.Sprintf(" · resumed %d messages from %s", len(snap.Messages), snap.SavedAt.Format("2006-01-02 15:04"))
			} else {
				msg += " · new session"
			}
		}
		t.event("info", msg)
	}
	if dir == t.promptDir {
		return ""
	}
	t.promptDir = dir
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." {
		return fmt.Sprintf("[The user is now in the project root, %s.]", root)
	}
	return fmt.Sprintf("[The user is now in %s/ inside the project (%s).]", rel, dir)
}

// ---- system prompts per project --------------------------------------------

var (
	systemPromptMu    sync.Mutex
	systemPromptCache = map[string]string{}
)

// systemPromptIn is the system prompt for a project directory, computed
// once per directory: within a session it must stay byte-identical, as the
// start of the prefix the engine caches.
func systemPromptIn(dir string) string {
	systemPromptMu.Lock()
	defer systemPromptMu.Unlock()
	if p, ok := systemPromptCache[dir]; ok {
		return p
	}
	p := systemPromptFor(dir, probeEnvironment())
	systemPromptCache[dir] = p
	return p
}

// ---- completion ------------------------------------------------------------

// completeDir completes the directory being typed after cd, relative to
// cwd: the whole name when one directory matches, the common part when
// several do (and the list).
func completeDir(partial, cwd string) (completed string, matches []string) {
	dirPart, base := filepath.Split(partial)
	look := dirPart
	home, _ := os.UserHomeDir()
	switch {
	case strings.HasPrefix(look, "~/"):
		look = filepath.Join(home, look[2:])
	case look == "":
		look = cwd
	case !filepath.IsAbs(look):
		look = filepath.Join(cwd, look)
	}
	entries, err := os.ReadDir(look)
	if err != nil {
		return partial, nil
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, base) || (strings.HasPrefix(name, ".") && !strings.HasPrefix(base, ".")) {
			continue
		}
		if e.IsDir() || isDirLink(filepath.Join(look, name)) {
			matches = append(matches, name+"/")
		}
	}
	sort.Strings(matches)
	switch len(matches) {
	case 0:
		return partial, nil
	case 1:
		return dirPart + matches[0], nil
	}
	common := matches[0]
	for _, m := range matches[1:] {
		for !strings.HasPrefix(m, common) {
			common = common[:len(common)-1]
		}
	}
	return dirPart + common, matches
}

func isDirLink(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}
