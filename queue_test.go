package main

import (
	"testing"
	"time"

	"github.com/guffelman/claude-switcher/sessions"
)

func TestWorkQueueOrder(t *testing.T) {
	now := time.Now()
	q := newWorkQueue()
	q.push(sessions.Session{ID: "bot-new", Automated: true, ModTime: now})
	q.push(sessions.Session{ID: "old", ModTime: now.Add(-time.Hour)})
	q.push(sessions.Session{ID: "new", ModTime: now.Add(-time.Minute)})
	q.close()

	var got []string
	for {
		s, ok := q.pop()
		if !ok {
			break
		}
		got = append(got, s.ID)
	}
	want := []string{"new", "old", "bot-new"}
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Errorf("order %v, want %v", got, want)
	}
}

func TestWorkQueuePopWaitsForPush(t *testing.T) {
	q := newWorkQueue()
	got := make(chan string)
	go func() {
		s, _ := q.pop()
		got <- s.ID
	}()
	q.push(sessions.Session{ID: "a"})
	if id := <-got; id != "a" {
		t.Errorf("got %q", id)
	}
	q.close()
	if _, ok := q.pop(); ok {
		t.Error("pop on a closed, empty queue should report false")
	}
}
