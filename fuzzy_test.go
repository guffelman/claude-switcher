package main

import (
	"testing"

	"github.com/guffelman/claude-switcher/sessions"
	"github.com/guffelman/claude-switcher/summary"
)

func TestFuzzyMatch(t *testing.T) {
	cases := []struct {
		pattern, text string
		ok            bool
	}{
		{"vpo", "Victory-family Performance Optimization", true},
		{"hlc", "homelab-control", true},
		{"swtchr", "claude-switcher", true},
		{"xyz", "claude-switcher", false},
		{"CS", "claude-switcher", true},
	}
	for _, c := range cases {
		if _, _, ok := fuzzyMatch(c.pattern, c.text); ok != c.ok {
			t.Errorf("fuzzyMatch(%q, %q) ok = %v", c.pattern, c.text, ok)
		}
	}
	tight, _, _ := fuzzyMatch("perf", "Performance tuning")
	loose, _, _ := fuzzyMatch("perf", "please extract raw files")
	if tight <= loose {
		t.Errorf("a run at a word start (%d) should beat scattered letters (%d)", tight, loose)
	}
}

func TestSearchRanksAndRequiresEveryWord(t *testing.T) {
	sw := &item{s: sessions.Session{ID: "a", Cwd: "/x/Tools/claude-switcher", Title: "Claude Switcher Project Update"}}
	pi := &item{s: sessions.Session{ID: "b", Cwd: "/x/homelab-control-travelpi", Title: "Raspberry Pi image"},
		sum: &summary.Summary{Text: "Built a travel router image for Jamaica."}}

	if _, _, ok := searchScore(pi, "jamaica"); !ok {
		t.Error("a word only in the summary should match as plain text")
	}
	if _, _, ok := searchScore(pi, "pi swtchr"); ok {
		t.Error("every word has to match")
	}
	a, pos, ok := searchScore(sw, "swtch")
	b, _, ok2 := searchScore(pi, "swtch")
	if !ok || ok2 && b >= a {
		t.Errorf("switcher should rank first: %d vs %d (%v)", a, b, ok2)
	}
	if len(pos) == 0 {
		t.Error("title matches should be reported for highlighting")
	}
}
