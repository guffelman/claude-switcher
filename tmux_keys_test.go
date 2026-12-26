package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestPaneBindingsKeepsOnlyScrollingSelectingAndLeftClicks(t *testing.T) {
	got := paneBindings(strings.Join([]string{
		`bind-key  -T root MouseDown1Pane            select-pane -t = \\; send-keys -M`,
		`bind-key  -T root S-MouseUp1Pane            run-shell -b "open"`,
		`bind-key  -T root S-MouseDrag1Pane          copy-mode -M`,
		`bind-key  -T root WheelUpPane               copy-mode -e`,
		`bind-key  -T root MouseDown3Pane            display-menu`,
		`bind-key  -T root M-MouseDown3Pane          display-menu`,
		`bind-key  -T root C-MouseDrag1Pane          new-pane -M`,
		`bind-key  -T root M-MouseDrag1Pane          move-pane -M`,
		`bind-key  -T root MouseDown1Status          switch-client -t =`,
		`bind-key  -T root F5                        new-window`,
	}, "\n"))
	if n := strings.Count(got, "bind-key  -T claude-switcher"); n != 4 {
		t.Errorf("%d bindings kept, want 4:\n%s", n, got)
	}
	if !strings.HasSuffix(got, "S-MouseDrag1Pane if-shell -F '#{||:#{pane_in_mode},#{mouse_any_flag}}' 'send-keys -M' 'copy-mode -M'\n") {
		t.Errorf("shift and drag should reach a program that takes the mouse:\n%s", got)
	}
	for _, unwanted := range []string{"-T root", "display-menu", "new-pane", "move-pane", "switch-client", "new-window"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("%q should be gone:\n%s", unwanted, got)
		}
	}
}

func TestTmuxShellWord(t *testing.T) {
	if got := tmuxShellWord("/a b/it's#1"); got != `'/a b/it'\''s##1'` {
		t.Errorf("got %s", got)
	}
}

func TestHideTmuxOnARunningSession(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux here")
	}
	t.Setenv("TMUX", "")
	dir, err := os.MkdirTemp("/tmp", "cs")
	must(t, err)
	defer os.RemoveAll(dir)
	t.Setenv("TMUX_TMPDIR", dir)
	if _, err := tmuxRun("new-session", "-d", "-s", "claude-a-1", "sleep 30", ";", "new-session", "-d", "-s", "claude-a-12", "sleep 30"); err != nil {
		t.Fatal(err)
	}
	defer tmuxRun("kill-server")
	must(t, hideTmux("claude-a-1"))
	for name, want := range map[string]string{"claude-a-1": "None None " + tmuxKeyTable, "claude-a-12": "C-b None root"} {
		got, err := tmuxRun("display-message", "-p", "-t", "="+name+":", "#{prefix} #{prefix2} #{key-table}")
		must(t, err)
		if got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	if keys, err := tmuxRun("list-keys", "-T", tmuxKeyTable); err != nil || !strings.Contains(keys, "WheelUpPane") || strings.Contains(keys, "display-menu") {
		t.Errorf("keys: %v\n%s", err, keys)
	}
}
