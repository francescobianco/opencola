package cmd

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/francescobianco/opencola/agent"
	"github.com/francescobianco/opencola/config"
	"github.com/francescobianco/opencola/provider"
	"github.com/francescobianco/opencola/session"
)

// persister saves the conversation of the current project directory after
// every run and, when the engine supports it, the engine's KV cache on exit.
// "opencola --continue" puts both back, so a project resumes warm.
type persister struct {
	cwd      string
	path     string
	slotFile string
	slot     int // engine slot holding our conversation
}

func newPersister() *persister {
	cwd, _ := os.Getwd()
	return newPersisterIn(cwd)
}

// newPersisterIn keeps the conversation of the project in cwd.
func newPersisterIn(cwd string) *persister {
	key := session.Key(cwd)
	return &persister{
		cwd:      cwd,
		path:     session.Path(config.DefaultSessionDir(), cwd),
		slotFile: "opencola-" + key + ".bin",
	}
}

// prepare pins the main lane to one engine slot when the engine has several,
// so that the slot to save or restore is known.
func (p *persister) prepare(prov provider.Provider, baseURL string) {
	store, ok := prov.(provider.SlotStore)
	if !ok {
		return
	}
	if engineSlots(baseURL) > 1 {
		store.PinSlot(p.slot)
	}
}

// save writes the conversation. slotSaved records whether the engine cache
// saved alongside it is current.
func (p *persister) save(ag *agent.Agent, prov provider.Provider, baseURL string, slotSaved bool) error {
	msgs := ag.Messages()
	if len(msgs) == 0 || prov == nil {
		return nil
	}
	snap := &session.Snapshot{
		CWD:      p.cwd,
		Provider: prov.Name(),
		Model:    prov.ModelName(),
		BaseURL:  baseURL,
		SavedAt:  time.Now(),
		Messages: msgs,
	}
	if slotSaved {
		snap.SlotFile = p.slotFile
	}
	return snap.Save(p.path)
}

// saveSlot asks the engine to write its KV cache for our slot. It returns
// false without error when the engine cannot (llama.cpp needs
// --slot-save-path).
func (p *persister) saveSlot(prov provider.Provider) (bool, error) {
	store, ok := prov.(provider.SlotStore)
	if !ok {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := store.SlotSave(ctx, p.slot, p.slotFile); err != nil {
		if unsupported(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// resume loads the saved conversation into ag and, when the model is the
// same and a cache file was saved, restores the engine cache.
func (p *persister) resume(ag *agent.Agent, prov provider.Provider) (snap *session.Snapshot, warm bool, err error) {
	snap, err = session.LoadSnapshot(p.path)
	if err != nil {
		return nil, false, err
	}
	ag.Restore(snap.Messages)
	store, ok := prov.(provider.SlotStore)
	if !ok || snap.SlotFile == "" || snap.Model != prov.ModelName() {
		return snap, false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := store.SlotRestore(ctx, p.slot, snap.SlotFile); err != nil {
		return snap, false, nil // a cold start still works
	}
	store.PinSlot(p.slot)
	return snap, true, nil
}

func unsupported(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "slot-save-path") || strings.Contains(msg, "HTTP 501") ||
		strings.Contains(msg, "HTTP 404") || strings.Contains(msg, "not supported")
}

// engineSlots reads the number of parallel slots from llama.cpp's /props.
// It returns 0 when unknown.
func engineSlots(baseURL string) int {
	if baseURL == "" || strings.HasPrefix(baseURL, "unix://") {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(strings.TrimRight(baseURL, "/"), "/v1")+"/props", nil)
	if err != nil {
		return 0
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	var props struct {
		TotalSlots int `json:"total_slots"`
	}
	if json.NewDecoder(resp.Body).Decode(&props) != nil {
		return 0
	}
	return props.TotalSlots
}
