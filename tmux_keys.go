package main

import (
	"fmt"
	"os/exec"
	"regexp"
	"strings"
)

const tmuxKeyTable = "claude-switcher"

var keptBinding = regexp.MustCompile(`^bind-key +(?:-r +)?-T root +(?:S-)?(?:MouseDown1|MouseUp1|MouseDrag1|DoubleClick1|TripleClick1|WheelUp|WheelDown)Pane +`)

func paneBindings(rootKeys string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "bind-key -T %s User0 {}\nunbind-key -a -T %s\n", tmuxKeyTable, tmuxKeyTable)
	for _, line := range strings.Split(rootKeys, "\n") {
		if keptBinding.MatchString(line) {
			b.WriteString(strings.Replace(line, "-T root", "-T "+tmuxKeyTable, 1) + "\n")
		}
	}
	fmt.Fprintf(&b, "bind-key -T %s S-MouseDrag1Pane if-shell -F '#{||:#{pane_in_mode},#{mouse_any_flag}}' 'send-keys -M' 'copy-mode -M'\n", tmuxKeyTable)
	return b.String()
}

func loadTmuxKeys() error {
	keys, err := tmuxRun("list-keys", "-T", "root")
	if err != nil {
		return err
	}
	cmd := exec.Command("tmux", "source-file", "-")
	cmd.Stdin = strings.NewReader(paneBindings(keys))
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("tmux source-file: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func hideTmux(session string) error {
	if err := loadTmuxKeys(); err != nil {
		return err
	}
	target := "=" + session + ":"
	_, err := tmuxRun("set-option", "-t", target, "prefix", "None", ";",
		"set-option", "-t", target, "prefix2", "None", ";",
		"set-option", "-t", target, "key-table", tmuxKeyTable)
	return err
}

func tmuxShellWord(s string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(s, "'", `'\''`), "#", "##") + "'"
}

func tmuxQuoted(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`).Replace(s) + `"`
}
