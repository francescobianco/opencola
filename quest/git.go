package quest

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// A quest always lives in a git repository and works on its own mission
// branch, quest/<name>. After every cycle OpenCola commits the work (and the
// journal), and pushes the branch to origin when there is one, so a quest can
// be followed from anywhere through its commits.

// MissionFile, at the root of the repository, defines the quest when present.
// It is read again at every cycle: editing it (and pushing) steers the quest.
const MissionFile = "QUEST.md"

func git(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return text, fmt.Errorf("git %s: %s", args[0], firstLine(text, 300))
	}
	return text, nil
}

// RepoRoot returns the top directory of the git repository containing dir.
func RepoRoot(dir string) (string, error) {
	root, err := git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("%s is not a git repository: a quest needs one (git init, or clone its repo)", dir)
	}
	return root, nil
}

// Branch is the quest's mission branch: quest/<name> unless set otherwise.
func (q *Quest) Branch() string {
	if q.BranchName != "" {
		return q.BranchName
	}
	return "quest/" + q.Name
}

// SetBranch changes the branch the quest works on, from its next start.
func (q *Quest) SetBranch(branch string) error {
	branch = strings.TrimSpace(branch)
	if branch == "" || strings.ContainsAny(branch, " ~^:?*[\\") || strings.HasPrefix(branch, "-") {
		return fmt.Errorf("invalid branch name %q", branch)
	}
	q.BranchName = branch
	if branch == "quest/"+q.Name {
		q.BranchName = ""
	}
	return writeJSON(filepath.Join(q.dir(), questFile), q)
}

// Mission is the quest's definition: QUEST.md when the repository has one,
// otherwise the objective it was started with.
func (q *Quest) Mission() string {
	if data, err := os.ReadFile(filepath.Join(q.Workspace, MissionFile)); err == nil {
		if text := strings.TrimSpace(string(data)); text != "" {
			return text
		}
	}
	return q.Objective
}

// Remote is the URL of origin, or "" when the repository has none.
func (q *Quest) Remote() string {
	url, err := git(q.Workspace, "remote", "get-url", "origin")
	if err != nil {
		return ""
	}
	return url
}

// prepareRepo puts the repository on the mission branch, creating it (from
// origin's copy when one exists) the first time.
func (q *Quest) prepareRepo() error {
	ws := q.Workspace
	if _, err := RepoRoot(ws); err != nil {
		return err
	}
	branch := q.Branch()
	current, _ := git(ws, "rev-parse", "--abbrev-ref", "HEAD")
	if current == branch {
		return nil
	}
	if dirty, _ := git(ws, "status", "--porcelain", "--untracked-files=no"); dirty != "" {
		return fmt.Errorf("the repository has uncommitted changes on %s: commit or stash them before the quest moves to %s", current, branch)
	}
	if _, err := git(ws, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		_, err := git(ws, "checkout", "-q", branch)
		return err
	}
	if q.Remote() != "" {
		_, _ = git(ws, "fetch", "-q", "origin", branch)
		if _, err := git(ws, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+branch); err == nil {
			_, err := git(ws, "checkout", "-q", "-b", branch, "--track", "origin/"+branch)
			return err
		}
	}
	if _, err := git(ws, "rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		_, err := git(ws, "checkout", "-q", "--orphan", branch) // empty repository
		return err
	}
	_, err := git(ws, "checkout", "-q", "-b", branch)
	return err
}

// commitAll commits everything in the workspace; it reports false when
// there was nothing to commit.
func (q *Quest) commitAll(message string) (bool, error) {
	if _, err := git(q.Workspace, "add", "-A"); err != nil {
		return false, err
	}
	if staged, _ := git(q.Workspace, "diff", "--cached", "--name-only"); staged == "" {
		return false, nil
	}
	_, err := git(q.Workspace, "commit", "-q", "-m", message)
	return err == nil, err
}

// push sends the mission branch to origin.
func (q *Quest) push() error {
	_, err := git(q.Workspace, "push", "-q", "-u", "origin", q.Branch())
	return err
}

// ignoreLiveFiles keeps the quest's volatile files out of the commits.
func (q *Quest) ignoreLiveFiles() {
	_ = os.WriteFile(filepath.Join(q.dir(), ".gitignore"), []byte("state.json\nSTOP\n"), 0o644)
}
