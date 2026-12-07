package tools

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// FileState remembers which files (and which parts of them) are already in
// the model's context during one conversation. A second read of an unchanged
// file then costs one line instead of the whole file again, and a changed
// file costs only its diff. On a slow machine a re-read file can cost a
// minute of prefill.
//
// A nil *FileState disables tracking.
type FileState struct {
	mu   sync.Mutex
	seen map[string]*seenFile
}

type seenFile struct {
	hash    [32]byte
	content string // the version the model last saw, for diffs
	whole   bool   // the whole file is in context (read or written)
	ranges  [][2]int
}

// NewFileState returns an empty tracker.
func NewFileState() *FileState { return &FileState{seen: map[string]*seenFile{}} }

// Forget clears the tracker: the conversation lost what it had seen
// (cleared, rolled back or restarted).
func (s *FileState) Forget() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.seen = map[string]*seenFile{}
	s.mu.Unlock()
}

func key(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return filepath.Clean(path)
}

// markWhole records that the model has the whole file in context.
func (s *FileState) markWhole(path, content string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seen[key(path)] = &seenFile{hash: sha256.Sum256([]byte(content)), content: content, whole: true}
}

// updateIfWhole keeps a whole-file entry in step after the model changed the
// file itself (edit_file): the model knows the change.
func (s *FileState) updateIfWhole(path, content string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	f := s.seen[key(path)]
	whole := f != nil && f.whole
	s.mu.Unlock()
	if whole {
		s.markWhole(path, content)
	}
}

// markRange records that the model has lines [from, to] of the file.
func (s *FileState) markRange(path, content string, from, to int) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	h := sha256.Sum256([]byte(content))
	f := s.seen[key(path)]
	if f == nil || f.hash != h {
		f = &seenFile{hash: h, content: content}
		s.seen[key(path)] = f
	}
	f.ranges = append(f.ranges, [2]int{from, to})
}

// check reports what the model already has of a file: "unchanged" when the
// whole current content is in context, or a diff against the version it saw
// when that version was whole and the change is small. Otherwise "".
func (s *FileState) check(path, content string, from, to int) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.seen[key(path)]
	if f == nil {
		return ""
	}
	same := f.hash == sha256.Sum256([]byte(content))
	if same && f.whole {
		return fmt.Sprintf("%s is unchanged since it entered your context (the whole file is above). Use it from there instead of reading it again.", path)
	}
	if same && from > 0 {
		for _, r := range f.ranges {
			if r[0] <= from && to <= r[1] {
				return fmt.Sprintf("Lines %d-%d of %s are unchanged and already in your context above.", from, to, path)
			}
		}
	}
	if !same && f.whole && from == 0 {
		if d, ok := lineDiff(f.content, content, 60); ok {
			f.hash, f.content = sha256.Sum256([]byte(content)), content
			return fmt.Sprintf("%s changed since you last saw it. Diff against that version (the rest is as in your context):\n%s", path, d)
		}
	}
	return ""
}

// lineDiff describes the change between two versions as one hunk: the lines
// removed and added between the common prefix and suffix. ok is false when
// the hunk is larger than maxLines.
func lineDiff(old, new string, maxLines int) (string, bool) {
	a, b := strings.Split(old, "\n"), strings.Split(new, "\n")
	p := 0
	for p < len(a) && p < len(b) && a[p] == b[p] {
		p++
	}
	sa, sb := len(a), len(b)
	for sa > p && sb > p && a[sa-1] == b[sb-1] {
		sa--
		sb--
	}
	removed, added := a[p:sa], b[p:sb]
	if len(removed)+len(added) > maxLines {
		return "", false
	}
	var out strings.Builder
	fmt.Fprintf(&out, "@@ line %d: -%d +%d @@\n", p+1, len(removed), len(added))
	for _, l := range removed {
		out.WriteString("-" + l + "\n")
	}
	for _, l := range added {
		out.WriteString("+" + l + "\n")
	}
	return strings.TrimRight(out.String(), "\n"), true
}

func readText(path string) (string, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return "", err
	}
	return string(data), nil
}
