//go:build !unix

package llmq

import (
	"os"
	"sync"
)

// Without flock, the queue coordinates the calls of one process only.
var held sync.Map

func tryLock(path string) (*os.File, bool) {
	if _, loaded := held.LoadOrStore(path, true); loaded {
		return nil, false
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		held.Delete(path)
		return nil, false
	}
	return f, true
}

func unlock(f *os.File) {
	held.Delete(f.Name())
	f.Close()
}
