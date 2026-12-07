package session

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/francescobianco/opencola/provider"
)

type Session struct {
	Messages []provider.Message
}

func New() *Session {
	return &Session{
		Messages: make([]provider.Message, 0),
	}
}

func (s *Session) AddMessage(role, content string) {
	s.Messages = append(s.Messages, provider.Message{
		Role:    role,
		Content: content,
	})
}

func (s *Session) Add(m provider.Message) {
	s.Messages = append(s.Messages, m)
}

func (s *Session) Clear() {
	s.Messages = make([]provider.Message, 0)
}

// Snapshot is a saved conversation, kept per project directory so that
// "opencola --continue" can resume it.
type Snapshot struct {
	CWD      string             `json:"cwd"`
	Provider string             `json:"provider"`
	Model    string             `json:"model"`
	BaseURL  string             `json:"base_url"`
	SavedAt  time.Time          `json:"saved_at"`
	SlotFile string             `json:"slot_file,omitempty"` // engine KV cache saved with the conversation
	Messages []provider.Message `json:"messages"`
}

// Key identifies a project directory in file names.
func Key(cwd string) string {
	sum := sha256.Sum256([]byte(cwd))
	return hex.EncodeToString(sum[:])[:16]
}

// Path is where the snapshot of a project directory is stored.
func Path(dir, cwd string) string {
	return filepath.Join(dir, Key(cwd)+".json")
}

func (s *Snapshot) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func LoadSnapshot(path string) (*Snapshot, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s Snapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, err
	}
	return &s, nil
}
