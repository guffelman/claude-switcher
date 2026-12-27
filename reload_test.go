package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/guffelman/claude-switcher/sessions"
)

const reloadID = "0b9a1c2d-0000-4000-8000-000000000001"

func TestReloadArgsKeepsOptionsAndDropsHowItStarted(t *testing.T) {
	for _, c := range []struct{ old, mode, want string }{
		{"", "", "--resume ID"},
		{"--resume old", "auto", "--permission-mode auto --resume ID"},
		{"--session-id old fix-the-bug", "", "--resume ID"},
		{"-c --model opus", "", "--model opus --resume ID"},
		{"--permission-mode plan --verbose go", "auto", "--verbose --permission-mode auto --resume ID"},
		{"--permission-mode plan", "", "--permission-mode plan --resume ID"},
		{"--add-dir /a /b --effort high", "", "--add-dir /a /b --effort high --resume ID"},
		{"--remote-control name --dangerously-skip-permissions hello", "", "--remote-control name --dangerously-skip-permissions --resume ID"},
		{"--append-system-prompt --terse --worktree w", "", "--append-system-prompt --terse --resume ID"},
		{"--dangerously-skip-permissions --verbose", "plan", "--allow-dangerously-skip-permissions --verbose --permission-mode plan --resume ID"},
		{"--dangerously-skip-permissions", "bypassPermissions", "--dangerously-skip-permissions --permission-mode bypassPermissions --resume ID"},
		{"--allow-dangerously-skip-permissions", "bypassPermissions", "--allow-dangerously-skip-permissions --permission-mode bypassPermissions --resume ID"},
		{"--permission-mode bypassPermissions", "manual", "--permission-mode manual --resume ID"},
		{"--permission-mode=bypassPermissions", "bypassPermissions", "--permission-mode bypassPermissions --resume ID"},
		{"--permission-mode plan", "bypassPermissions", "--resume ID"},
		{"--future=1 --newer --model=opus -- prompt", "", "--future=1 --newer --model=opus --resume ID"},
	} {
		got, err := reloadArgs(strings.Fields(c.old), "ID", c.mode, "")
		must(t, err)
		if strings.Join(got, " ") != c.want {
			t.Errorf("reloadArgs(%q, %q) = %q, want %q", c.old, c.mode, got, c.want)
		}
	}
	if _, err := reloadArgs([]string{"--future", "value"}, "ID", "", ""); err == nil {
		t.Error("an unknown option with a value should stop the reload")
	}
	if got, _ := reloadArgs([]string{"--model", "opus"}, "", "", ""); !slices.Equal(got, []string{"--model", "opus"}) {
		t.Errorf("a session with no conversation starts fresh, got %q", got)
	}
}

func TestReloadArgsKeepsTheEffortInUse(t *testing.T) {
	got, err := reloadArgs(strings.Fields("--effort high --verbose"), "ID", "auto", "low")
	must(t, err)
	if want := "--verbose --permission-mode auto --effort low --resume ID"; strings.Join(got, " ") != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestLastEffortReadsTheNewestReply(t *testing.T) {
	dir := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(dir, "projects", "p"), 0o700))
	file := filepath.Join(dir, "projects", "p", reloadID+".jsonl")
	for content, want := range map[string]string{
		"": "",
		`{"type":"assistant","effort":"high"}` + "\n" + `{"type":"assistant","effort":"low"}` + "\n" + `{"type":"user","effort":"max"}` + "\n": "low",
		`{"type":"assistant","effort":"high"}` + "\n" + `{"type":"assistant","effort":"low","isSidechain":true}`:                               "high",
		`{"type":"assistant","effort":"--resume"}`: "",
	} {
		must(t, os.WriteFile(file, []byte(content), 0o600))
		if got, err := lastEffort(dir, reloadID); err != nil || got != want {
			t.Errorf("%q: %q, %v; want %q", content, got, err, want)
		}
	}
}

func TestReadPromptBox(t *testing.T) {
	rule := "\x1b[38;5;244m" + strings.Repeat("─", 20) + "\x1b[39m\n"
	footer := "  status line\n  \x1b[38;5;2m⏵⏵ auto mode on\x1b[39m (shift+tab to cycle)\n\n"
	for _, c := range []struct {
		name, screen string
		want         promptBox
	}{
		{"empty", rule + "❯ \n" + rule + footer, promptBox{true, false, "auto"}},
		{"suggestion", rule + "❯ \x1b[2mTry \"fix it\"\x1b[0m\n" + rule + footer, promptBox{true, false, "auto"}},
		{"draft", rule + "\x1b[38;5;2m❯\x1b[39m half typed\n" + rule + footer, promptBox{true, true, "auto"}},
		{"draft on its second line", rule + "❯ \n  more\n" + rule + footer, promptBox{true, true, "auto"}},
		{"no mode", rule + "❯ \n" + rule + "  ? for shortcuts\n", promptBox{true, false, ""}},
		{"status line names a mode", rule + "❯ \n" + rule + "  bypass permissions on\n  ⏸ plan mode on (shift+tab to cycle)\n", promptBox{true, false, "plan"}},
		{"status line copies the mode line", rule + "❯ \n" + rule + "  ⏵⏵ bypass permissions on\n  ⏸ plan mode on (shift+tab to cycle)\n", promptBox{true, false, ""}},
		{"mode after other text", rule + "❯ \n" + rule + "  branch ⏵⏵ bypass permissions on\n", promptBox{true, false, ""}},
		{"question", rule + " Allow this?\n ❯ 1. Yes\n", promptBox{}},
		{"menu between rules", rule + " Pick one\n ❯ 1. Yes\n" + rule, promptBox{}},
	} {
		if got := readPromptBox(c.screen); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestPickTargets(t *testing.T) {
	found := []reloadTarget{
		{id: reloadID, name: "claude-a-1", live: sessions.Live{PID: 1}},
		{id: "0b9a1c2e-0000-4000-8000-000000000002", name: "claude-b-2", live: sessions.Live{PID: 2}},
		{id: "ffffffff-0000-4000-8000-000000000003", name: "other-app", live: sessions.Live{PID: 3}},
	}
	if got, err := pickTargets(found, "", true); err != nil || len(got) != 2 {
		t.Errorf("--all = %v, %v; want only sessions claude-switcher started", got, err)
	}
	if got, err := pickTargets(found, reloadID, true); err != nil || len(got) != 2 {
		t.Errorf("--all from inside a session = %v, %v", got, err)
	}
	for ref, want := range map[string]int{"0b9a1c2d": 1, "ffffffff": 3, "claude-b-2": 2} {
		if got, err := pickTargets(found, ref, false); err != nil || len(got) != 1 || got[0].live.PID != want {
			t.Errorf("pick %q = %v, %v", ref, got, err)
		}
	}
	for _, ref := range []string{"0b9a", "1234"} {
		if _, err := pickTargets(found, ref, false); err == nil {
			t.Errorf("pick %q should fail", ref)
		}
	}
}

func TestHasTranscriptNeedsAPrompt(t *testing.T) {
	dir := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(dir, "projects", "p"), 0o700))
	file := filepath.Join(dir, "projects", "p", reloadID+".jsonl")
	for content, want := range map[string]bool{
		"":                false,
		`{"type":"mode"}`: false,
		`{"type":"attachment","note":"\"type\":\"user\""}`:                                false,
		`{"type":"mode"}` + "\n" + `{"type":"user","message":{}}`:                         true,
		`{"type": "user", "message": {}}` + "\n":                                          true,
		`{"type":"mode","x":"` + strings.Repeat("x", 3<<20) + "\"}\n" + `{"type":"user"}`: true,
	} {
		must(t, os.WriteFile(file, []byte(content), 0o600))
		if got, err := hasTranscript(dir, reloadID); err != nil || got != want {
			t.Errorf("%.40q: %v, %v; want %v", content, got, err, want)
		}
	}
	must(t, os.Remove(file))
	if got, err := hasTranscript(dir, reloadID); got || err != nil {
		t.Errorf("no file: %v, %v", got, err)
	}
}

func TestProcessLaunchReadsArgumentsAndEnvironment(t *testing.T) {
	args, env, err := processLaunch(os.Getpid())
	if err != nil {
		t.Skip(err)
	}
	if !slices.Equal(args, os.Args) || !slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "PATH=") }) {
		t.Errorf("args = %q, want %q; %d variables", args, os.Args, len(env))
	}
}

func TestForceReloadSkipsWorkAndDraftsOnly(t *testing.T) {
	for _, c := range []struct {
		box    promptBox
		normal string
		forced string
	}{
		{promptBox{found: true, mode: "auto"}, "", ""},
		{promptBox{found: true, draft: true, mode: "auto"}, "it holds an unsent message", ""},
		{promptBox{}, "a question or menu is open", "a question or menu is open"},
		{promptBox{found: true}, "its permission mode cannot be read from the screen", "its permission mode cannot be read from the screen"},
	} {
		if got := c.box.blocked(false); got != c.normal {
			t.Errorf("%+v: %q, want %q", c.box, got, c.normal)
		}
		if got := c.box.blocked(true); got != c.forced {
			t.Errorf("%+v forced: %q, want %q", c.box, got, c.forced)
		}
	}
}

func TestReloadMessageIsSentOnceAndOnlyToAConversation(t *testing.T) {
	args, err := reloadArgs(strings.Fields("--add-dir /a /b"), "ID", "auto", "")
	must(t, err)
	sent := withMessage(args, "ID", "keep going; please")
	if want := []string{"--add-dir", "/a", "/b", "--permission-mode", "auto", "--resume", "ID", "--", "keep going; please"}; !slices.Equal(sent, want) {
		t.Errorf("got %q, want %q", sent, want)
	}
	again, err := reloadArgs(sent, "ID", "auto", "")
	must(t, err)
	if !slices.Equal(again, args) {
		t.Errorf("the next reload repeats the message: %q", again)
	}
	if got := withMessage(args, "ID", ""); !slices.Equal(got, args) {
		t.Errorf("no message: %q", got)
	}
	if got := withMessage(args, "", "continue"); !slices.Equal(got, args) {
		t.Errorf("a session with no conversation got a message: %q", got)
	}
}
