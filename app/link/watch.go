package link

import (
	"context"
	"sync"
	"time"

	"github.com/monbooru/moncore/logx"
)

// Watch keeps what the last probe of a peer found, for the light: the
// connection word, the peer's version, and why its API does not match.
type Watch struct {
	// Peer heads the warning a new mismatch logs.
	Peer string
	// TTL is how long an answer serves; under the light's 15 s poll, so an
	// open page still refreshes on schedule.
	TTL time.Duration
	// Key changes with the link's address and token: an answer about an
	// older one is dropped and the probe run again.
	Key   func() string
	Probe func(ctx context.Context) (conn, version, mismatch string)

	mu                      sync.Mutex
	conn, version, mismatch string
	at                      time.Time
}

// Seed is the last answer, conn "" before the first.
func (w *Watch) Seed() (conn, version string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.conn, w.version
}

// Status is the last answer while fresh, else a new probe's. The probe runs
// unlocked so a slow peer never serializes page renders.
func (w *Watch) Status(ctx context.Context) (conn, version string) {
	w.mu.Lock()
	if w.conn != "" && time.Since(w.at) < w.TTL {
		conn, version = w.conn, w.version
		w.mu.Unlock()
		return conn, version
	}
	w.mu.Unlock()

	key := w.Key()
	conn, version, mismatch := w.Probe(ctx)
	// A page left mid-probe says nothing about the peer; a timeout does.
	if ctx.Err() == context.Canceled {
		return w.Seed()
	}

	w.mu.Lock()
	// A save stores the config before it forgets this answer, so one about
	// the link it replaced cannot land after the forget.
	if w.Key() != key {
		w.mu.Unlock()
		return w.Status(ctx)
	}
	if mismatch != "" && mismatch != w.mismatch {
		logx.Warnf("%s: %s", w.Peer, mismatch)
	}
	w.conn, w.version, w.mismatch, w.at = conn, version, mismatch, time.Now()
	w.mu.Unlock()
	return conn, version
}

func (w *Watch) Mismatch() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.mismatch
}

// Forget drops the last answer, so the next Status probes.
func (w *Watch) Forget() {
	w.mu.Lock()
	w.conn = ""
	w.mu.Unlock()
}
