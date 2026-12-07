package quest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

// The registry remembers which workspaces have quests, so that the panel
// can show every quest on the machine.

var registryMu sync.Mutex

// RegistryPath is ~/.config/opencola/quests.json.
func RegistryPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".opencola", "quests.json")
	}
	return filepath.Join(home, ".config", "opencola", "quests.json")
}

// Register adds a workspace to the registry.
func Register(workspace string) {
	registryMu.Lock()
	defer registryMu.Unlock()
	list := readRegistry()
	for _, w := range list {
		if w == workspace {
			return
		}
	}
	list = append(list, workspace)
	sort.Strings(list)
	path := RegistryPath()
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	data, _ := json.MarshalIndent(map[string][]string{"workspaces": list}, "", "  ")
	_ = os.WriteFile(path, data, 0o644)
}

// Workspaces lists the registered workspaces that still exist.
func Workspaces() []string {
	registryMu.Lock()
	defer registryMu.Unlock()
	var out []string
	for _, w := range readRegistry() {
		if _, err := os.Stat(Root(w)); err == nil {
			out = append(out, w)
		}
	}
	return out
}

func readRegistry() []string {
	data, err := os.ReadFile(RegistryPath())
	if err != nil {
		return nil
	}
	var reg struct {
		Workspaces []string `json:"workspaces"`
	}
	_ = json.Unmarshal(data, &reg)
	return reg.Workspaces
}
