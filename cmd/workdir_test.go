package cmd

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProjectRootAndResolveDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	repo := filepath.Join(home, "repo")
	sub := filepath.Join(repo, "src", "pkg")
	plain := filepath.Join(home, "notes")
	for _, d := range []string{filepath.Join(repo, ".git"), sub, plain} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if r := projectRoot(sub); r != repo {
		t.Errorf("root of %s: %s", sub, r)
	}
	if r := projectRoot(plain); r != plain {
		t.Errorf("root of a plain dir: %s", r)
	}
	cases := []struct{ arg, cwd, prev, want string }{
		{"..", sub, "", filepath.Join(repo, "src")},
		{".", sub, "", sub},
		{"", sub, "", home},
		{"~", sub, "", home},
		{"~/notes", sub, "", plain},
		{"-", sub, plain, plain},
		{"src/pkg", repo, "", sub},
		{"'" + plain + "'", repo, "", plain},
	}
	for _, c := range cases {
		got, err := resolveDir(c.arg, c.cwd, c.prev)
		if err != nil || got != c.want {
			t.Errorf("cd %q from %s: %s %v", c.arg, c.cwd, got, err)
		}
	}
	for _, bad := range []string{"missing", "-"} {
		if _, err := resolveDir(bad, repo, ""); err == nil {
			t.Errorf("cd %q should fail", bad)
		}
	}
	if a, ok := cdArgument("cd  ../x "); !ok || a != "../x" {
		t.Errorf("cdArgument: %q %v", a, ok)
	}
	for _, notCd := range []string{"cdx", "cd a && ls", "please cd there"} {
		if _, ok := cdArgument(notCd); ok {
			t.Errorf("%q is not a cd", notCd)
		}
	}
}

func TestCompleteDir(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"alpha", "alpine", "beta", ".hidden"} {
		os.Mkdir(filepath.Join(dir, d), 0o755)
	}
	os.WriteFile(filepath.Join(dir, "always.txt"), nil, 0o644)
	if c, m := completeDir("b", dir); c != "beta/" || m != nil {
		t.Errorf("b: %q %v", c, m)
	}
	if c, m := completeDir("al", dir); c != "alp" || len(m) != 2 {
		t.Errorf("al: %q %v (files must not count)", c, m)
	}
	if c, _ := completeDir("", dir); c != "" {
		t.Errorf("empty: %q", c)
	}
	if c, _ := completeDir(".h", dir); c != ".hidden/" {
		t.Errorf(".h: %q", c)
	}
	if c, _ := completeDir("alpha/../be", dir); c != "alpha/../beta/" {
		t.Errorf("nested: %q", c)
	}
}
