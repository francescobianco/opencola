package cmd

import (
	"bufio"
	"io"
	"os"
	"sync"
	"time"
)

// keySource is the only reader of the terminal's input. Everything that
// reads keys in the TUI (the prompt, the model menu, the API key, the key
// watcher during a run) takes them from here, so that no two readers race
// for the same bytes and nothing typed ahead is lost between them.
type keySource struct {
	ch  chan rune
	mu  sync.Mutex
	err error
}

var (
	keysOnce sync.Once
	keysSrc  *keySource
)

// keys starts reading stdin on first use.
func keys() *keySource {
	keysOnce.Do(func() {
		keysSrc = newKeySource(os.Stdin)
	})
	return keysSrc
}

func newKeySource(in io.Reader) *keySource {
	k := &keySource{ch: make(chan rune, 4096)}
	go func() {
		r := bufio.NewReader(in)
		for {
			c, _, err := r.ReadRune()
			if err != nil {
				k.mu.Lock()
				k.err = err
				k.mu.Unlock()
				close(k.ch)
				return
			}
			k.ch <- c
		}
	}()
	return k
}

func (k *keySource) failure() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.err == nil {
		return io.EOF
	}
	return k.err
}

// ReadRune blocks until a key arrives.
func (k *keySource) ReadRune() (rune, int, error) {
	c, ok := <-k.ch
	if !ok {
		return 0, 0, k.failure()
	}
	return c, 1, nil
}

// ReadRuneTimeout waits at most d for a key; ok is false on timeout. It
// tells a lone Esc from the start of an escape sequence.
func (k *keySource) ReadRuneTimeout(d time.Duration) (rune, bool, error) {
	select {
	case c, ok := <-k.ch:
		if !ok {
			return 0, false, k.failure()
		}
		return c, true, nil
	case <-time.After(d):
		return 0, false, nil
	}
}

// runeReader is what the line editor reads from: the key source, or a
// bufio.Reader (the freebuff pilot, tests).
type runeReader interface {
	ReadRune() (rune, int, error)
}

// timedRuneReader can wait for a key with a deadline.
type timedRuneReader interface {
	ReadRuneTimeout(d time.Duration) (rune, bool, error)
}

// escapeWait is how long a lone Esc waits for the rest of a sequence:
// terminals send a sequence's bytes together.
const escapeWait = 40 * time.Millisecond

// nextAfterEscape reads the rune after an Esc; ok is false when Esc came
// alone.
func nextAfterEscape(r runeReader) (rune, bool) {
	if t, ok := r.(timedRuneReader); ok {
		c, got, _ := t.ReadRuneTimeout(escapeWait)
		return c, got
	}
	c, _, err := r.ReadRune()
	return c, err == nil
}
