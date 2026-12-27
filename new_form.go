package main

import (
	"context"
	"os"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	newMachine = iota
	newDir
	newGit
)

// placeForm asks where a new session goes, one chooser at a time.
type placeForm struct {
	step int
	n    newSession
	ch   chooser
}

func (b *browser) startNewForm() {
	b.form = &placeForm{n: newSession{machine: b.e.host, account: b.accountName()}}
	if sel := b.selected(); sel != nil {
		b.form.n.machine = sel.s.Machine
	}
	b.mode = creating
	b.formStep(newMachine)
}

func (b *browser) formStep(step int) {
	f := b.form
	f.step = step
	switch step {
	case newMachine:
		if len(b.e.cfg.Sessions.Machines) == 0 {
			b.formStep(newDir)
			return
		}
		opts := []option{{value: b.e.host, label: b.e.host, note: "this machine"}}
		for _, m := range b.e.cfg.Sessions.Machines {
			opts = append(opts, option{value: m.Name, label: m.Name, note: m.SSH})
		}
		f.ch = newChooser("New session on", opts, f.n.machine, false)
	case newDir:
		f.ch = newChooser("Directory on "+f.n.machine, b.knownDirs(f.n.machine), "", true)
		f.ch.paths = true
	case newGit:
		f.ch = newChooser("Git repo in "+f.n.dir, []option{
			{value: "auto", label: "if new or empty", note: "a folder with files, or one already in a repo, is left as it is"},
			{value: "yes", label: "yes", note: "start one unless it is already in a repo"},
			{value: "no", label: "no"},
		}, "auto", false)
	}
}

// knownDirs are the directories sessions on a machine ran in, newest first.
func (b *browser) knownDirs(machine string) []option {
	items := slices.Clone(b.items)
	slices.SortStableFunc(items, func(x, y *item) int { return y.s.ModTime.Compare(x.s.ModTime) })
	seen := map[string]bool{}
	var opts []option
	for _, it := range items {
		if it.s.Machine != machine || it.s.Automated || it.s.Cwd == "" || seen[it.s.Cwd] {
			continue
		}
		seen[it.s.Cwd] = true
		label := it.s.Cwd
		if machine == b.e.host {
			label = shortDir(label)
		}
		opts = append(opts, option{value: it.s.Cwd, label: label})
	}
	return opts
}

func (b *browser) formKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	f := b.form
	switch k.String() {
	case "ctrl+c":
		return b, tea.Quit
	case "esc":
		if f.step == newMachine || f.step == newDir && len(b.e.cfg.Sessions.Machines) == 0 {
			b.mode, b.form = normal, nil
			return b, nil
		}
		b.formStep(f.step - 1)
		return b, nil
	}
	v, ok := f.ch.update(k)
	if !ok {
		return b, nil
	}
	switch f.step {
	case newMachine:
		f.n.machine = v
		b.formStep(newDir)
	case newDir:
		f.n.dir = v
		b.formStep(newGit)
	case newGit:
		f.n.git = map[string]gitMode{"auto": gitAuto, "yes": gitAlways, "no": gitNever}[v]
		n := f.n
		b.after = func() error { return b.e.startNew(context.Background(), n, os.Stderr) }
		return b, tea.Quit
	}
	return b, nil
}

func (b *browser) formView() string {
	var out strings.Builder
	out.WriteString(b.form.ch.view(max(b.height-6, 3)))
	hints := []string{"enter", "choose", "↑↓", "move"}
	if b.form.step == newDir {
		hints = append(hints, "tab", "complete")
	}
	out.WriteString("\n" + keyHints(b.width, append(hints, "esc", "back", "ctrl+c", "quit")...))
	return out.String()
}
