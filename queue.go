package main

import (
	"sync"

	"github.com/guffelman/claude-switcher/sessions"
)

// workQueue hands out sessions to summarize, interactive ones before
// automated runs and newer before older, whatever order they were found in.
type workQueue struct {
	mu     sync.Mutex
	ready  sync.Cond
	items  []sessions.Session
	closed bool
}

func newWorkQueue() *workQueue {
	q := &workQueue{}
	q.ready.L = &q.mu
	return q
}

func (q *workQueue) push(s sessions.Session) {
	q.mu.Lock()
	q.items = append(q.items, s)
	q.mu.Unlock()
	q.ready.Signal()
}

func (q *workQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.ready.Broadcast()
}

func (q *workQueue) pop() (sessions.Session, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.items) == 0 && !q.closed {
		q.ready.Wait()
	}
	if len(q.items) == 0 {
		return sessions.Session{}, false
	}
	best := 0
	for i, s := range q.items {
		if before(s, q.items[best]) {
			best = i
		}
	}
	s := q.items[best]
	q.items = append(q.items[:best], q.items[best+1:]...)
	return s, true
}

func before(a, b sessions.Session) bool {
	if a.Automated != b.Automated {
		return !a.Automated
	}
	return a.ModTime.After(b.ModTime)
}
