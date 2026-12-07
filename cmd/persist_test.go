package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/francescobianco/opencola/agent"
	"github.com/francescobianco/opencola/provider"
)

// slotEngine fakes llama.cpp's slot API and records the slot actions.
type slotEngine struct {
	mu        sync.Mutex
	supported bool
	actions   []string
	lastSlot  any
}

func (e *slotEngine) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/props", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"total_slots":1,"default_generation_settings":{"n_ctx":8192}}`)
	})
	mux.HandleFunc("/slots/0", func(w http.ResponseWriter, r *http.Request) {
		if !e.supported {
			w.WriteHeader(http.StatusNotImplemented)
			fmt.Fprint(w, `{"error":{"message":"This server does not support slots action. Start it with --slot-save-path"}}`)
			return
		}
		var body struct{ Filename string }
		json.NewDecoder(r.Body).Decode(&body)
		e.mu.Lock()
		e.actions = append(e.actions, r.URL.Query().Get("action")+":"+body.Filename)
		e.mu.Unlock()
		fmt.Fprint(w, `{}`)
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		e.mu.Lock()
		e.lastSlot = req["id_slot"]
		e.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
	})
	return mux
}

func TestPersistRoundTripWithEngineCache(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	engine := &slotEngine{supported: true}
	srv := httptest.NewServer(engine.handler())
	defer srv.Close()
	base := srv.URL + "/v1"

	prov := provider.NewOpenAI("llama.cpp", "", "m", base)
	ag := agent.New(prov, nil)
	ag.SetSystemPrompt("sys")
	if _, err := ag.Run(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}

	p := newPersister()
	saved, err := p.saveSlot(prov)
	if err != nil || !saved {
		t.Fatalf("saveSlot: %v %v", saved, err)
	}
	if err := p.save(ag, prov, base, true); err != nil {
		t.Fatal(err)
	}

	// A new process resumes: same messages, cache restored into slot 0, and
	// the next request is pinned to that slot.
	prov2 := provider.NewOpenAI("llama.cpp", "", "m", base)
	ag2 := agent.New(prov2, nil)
	snap, warm, err := newPersister().resume(ag2, prov2)
	if err != nil || !warm || len(snap.Messages) != 3 {
		t.Fatalf("resume: warm=%v err=%v snap=%+v", warm, err, snap)
	}
	if got := ag2.Messages(); got[1].Content != "hello" || got[2].Content != "ok" {
		t.Fatalf("messages %+v", got)
	}
	if len(engine.actions) != 2 || !strings.HasPrefix(engine.actions[0], "save:opencola-") || !strings.HasPrefix(engine.actions[1], "restore:opencola-") {
		t.Fatalf("slot actions %v", engine.actions)
	}
	if _, err := ag2.Run(context.Background(), "again"); err != nil {
		t.Fatal(err)
	}
	if engine.lastSlot != float64(0) {
		t.Fatalf("request not pinned to slot 0: %v", engine.lastSlot)
	}
}

func TestPersistWithoutEngineSupport(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	engine := &slotEngine{supported: false}
	srv := httptest.NewServer(engine.handler())
	defer srv.Close()
	prov := provider.NewOpenAI("llama.cpp", "", "m", srv.URL+"/v1")

	p := newPersister()
	saved, err := p.saveSlot(prov)
	if err != nil || saved {
		t.Fatalf("unsupported engine: saved=%v err=%v", saved, err)
	}

	ag := agent.New(prov, nil)
	ag.Run(context.Background(), "hello")
	if err := p.save(ag, prov, srv.URL+"/v1", false); err != nil {
		t.Fatal(err)
	}
	_, warm, err := newPersister().resume(agent.New(prov, nil), prov)
	if err != nil || warm {
		t.Fatalf("resume without cache: warm=%v err=%v", warm, err)
	}
	if engine.lastSlot != nil {
		t.Fatalf("requests should not be pinned: %v", engine.lastSlot)
	}
}
