package cmd

import (
	"os"

	"github.com/francescobianco/opencola/llmq"
	"github.com/francescobianco/opencola/provider"
)

// joinQueue puts a session's provider in the machine-wide queue of its
// engine, shared with quests and other sessions, when the engine is local.
// owner names the session in the queue (tui, ocp); lane is the default lane
// of its calls ("" for task). Remote endpoints are returned unchanged.
func joinQueue(prov provider.Provider, baseURL string, local bool, owner, lane string) (provider.Provider, *llmq.Gate) {
	if !local || baseURL == "" {
		return prov, nil
	}
	cwd, _ := os.Getwd()
	gate, err := llmq.New(prov, baseURL, max(engineSlots(baseURL), 1), owner, cwd)
	if err != nil {
		return prov, nil
	}
	gate.DefaultLane = lane
	return gate, gate
}
