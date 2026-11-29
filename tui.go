package main

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/guffelman/claude-switcher/sessions"
	"github.com/guffelman/claude-switcher/summary"
)

type item struct {
	s       sessions.Session
	sum     *summary.Summary
	stale   bool
	working bool
	err     string
}

func (it *item) title() string {
	if it.sum != nil && it.sum.Title != "" {
		return it.sum.Title
	}
	return it.s.Name()
}

func (it *item) glyph() string {
	switch {
	case it.working:
		return working.Render("…")
	case it.err != "":
		return bad.Render("!")
	case it.sum != nil && it.stale:
		return dim.Render("~")
	case it.sum != nil:
		return good.Render("✓")
	}
	return dim.Render("·")
}

type evMsg sessionEvent

type doneMsg struct {
	status string
	err    error
	drop   string
	was    string
	update *sessions.Session
}

type mode int

const (
	normal mode = iota
	filtering
	moving
	confirming
)

const detailLines = 9

var (
	dim     = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	good    = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	bad     = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	working = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	head    = lipgloss.NewStyle().Bold(true)
	pick    = lipgloss.NewStyle().Reverse(true)
	mark    = lipgloss.NewStyle().Foreground(lipgloss.Color("5"))
)

type browser struct {
	e        *engine
	ctx      context.Context
	items    []*item
	byKey    map[string]*item
	view     []*item
	cursor   int
	top      int
	width    int
	height   int
	mode     mode
	input    textinput.Model
	filter   string
	showBots bool
	marked   map[string]bool
	accounts []Account
	account  int
	status   string
	listed   bool
	done     bool
	after    func() error
}

// browse runs the interactive list. Opening or merging leaves the list and
// hands the terminal to Claude.
func browse(e *engine) error {
	modelErr := e.useModel("")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	b := &browser{
		e: e, ctx: ctx, byKey: map[string]*item{}, marked: map[string]bool{},
		accounts: e.accounts(), account: -1, input: textinput.New(),
	}
	if modelErr != nil {
		b.status = "summaries off: " + modelErr.Error()
	}
	p := tea.NewProgram(b, tea.WithAltScreen())
	go e.run(ctx, false, modelErr == nil, func(ev sessionEvent) { p.Send(evMsg(ev)) })

	if _, err := p.Run(); err != nil {
		return err
	}
	cancel()
	if b.after != nil {
		return b.after()
	}
	return nil
}

func (b *browser) Init() tea.Cmd { return nil }

func (b *browser) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		b.width, b.height = msg.Width, msg.Height
		b.input.Width = msg.Width - 20
	case evMsg:
		b.event(sessionEvent(msg))
	case doneMsg:
		b.finish(msg)
	case tea.KeyMsg:
		return b.key(msg)
	}
	return b, nil
}

func (b *browser) event(ev sessionEvent) {
	switch ev.Event {
	case "session":
		it := &item{s: *ev.Session}
		b.items = append(b.items, it)
		b.byKey[ev.Key] = it
		b.refilter()
	case "summary":
		if it := b.byKey[ev.Key]; it != nil {
			it.sum, it.stale, it.working, it.err = ev.Summary, ev.Stale, false, ""
		}
	case "working":
		if it := b.byKey[ev.Key]; it != nil {
			it.working = true
		}
	case "error":
		if it := b.byKey[ev.Key]; it != nil {
			it.working, it.err = false, ev.Message
		} else {
			b.status = ev.Machine + ": " + ev.Message
		}
	case "status":
		b.status = ev.Message
	case "listed":
		b.listed = true
	case "done":
		b.done = true
	}
}

func (b *browser) finish(msg doneMsg) {
	b.status = msg.status
	if msg.err != nil {
		b.status = bad.Render(msg.err.Error())
	}
	if msg.drop != "" {
		b.items = slices.DeleteFunc(b.items, func(it *item) bool { return it.s.Key() == msg.drop })
		delete(b.byKey, msg.drop)
		delete(b.marked, msg.drop)
	}
	if msg.update != nil {
		if it := b.byKey[msg.was]; it != nil {
			it.s = *msg.update
			delete(b.byKey, msg.was)
			b.byKey[it.s.Key()] = it
			if b.marked[msg.was] {
				delete(b.marked, msg.was)
				b.marked[it.s.Key()] = true
			}
		}
	}
	b.refilter()
}

func (b *browser) refilter() {
	slices.SortStableFunc(b.items, func(x, y *item) int { return y.s.ModTime.Compare(x.s.ModTime) })
	var cur string
	if sel := b.selected(); sel != nil {
		cur = sel.s.Key()
	}
	b.view = b.view[:0]
	q := strings.ToLower(b.filter)
	for _, it := range b.items {
		hay := strings.ToLower(it.title() + " " + it.s.Cwd + " " + it.s.Machine + " " + it.s.ID + " " + it.s.FirstPrompt)
		if it.sum != nil {
			hay += " " + strings.ToLower(it.sum.Text)
		}
		if it.s.Automated && !b.showBots {
			continue
		}
		if q == "" || strings.Contains(hay, q) {
			b.view = append(b.view, it)
		}
	}
	for i, it := range b.view {
		if it.s.Key() == cur {
			b.cursor = i
		}
	}
	b.cursor = min(b.cursor, max(len(b.view)-1, 0))
}

func (b *browser) selected() *item {
	if b.cursor < 0 || b.cursor >= len(b.view) {
		return nil
	}
	return b.view[b.cursor]
}

func (b *browser) key(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	if b.mode != normal {
		return b.prompt(k)
	}
	sel := b.selected()
	switch k.String() {
	case "q", "ctrl+c":
		return b, tea.Quit
	case "esc":
		b.filter = ""
		b.refilter()
	case "up", "k":
		b.cursor = max(b.cursor-1, 0)
	case "down", "j":
		b.cursor = min(b.cursor+1, max(len(b.view)-1, 0))
	case "pgup":
		b.cursor = max(b.cursor-b.listHeight(), 0)
	case "pgdown":
		b.cursor = min(b.cursor+b.listHeight(), max(len(b.view)-1, 0))
	case "home", "g":
		b.cursor = 0
	case "end", "G":
		b.cursor = max(len(b.view)-1, 0)
	case "/":
		b.startPrompt(filtering, "filter: ", b.filter)
	case "h":
		b.showBots = !b.showBots
		b.refilter()
	case "a":
		b.account++
		if b.account >= len(b.accounts) {
			b.account = -1
		}
	case " ":
		if sel != nil {
			b.marked[sel.s.Key()] = !b.marked[sel.s.Key()]
			b.cursor = min(b.cursor+1, max(len(b.view)-1, 0))
		}
	case "enter":
		if sel != nil {
			s, acct := sel.s, b.accountName()
			b.after = func() error { return b.e.open(context.Background(), s, acct) }
			return b, tea.Quit
		}
	case "w":
		if sel != nil {
			s, acct := sel.s, b.accountName()
			return b, func() tea.Msg {
				return doneMsg{status: "opened " + s.ID[:8] + " in a new window", err: b.e.openWindow(s, acct)}
			}
		}
	case "d":
		if sel != nil {
			b.startPrompt(confirming, "trash \""+sel.title()+"\"? y/n ", "")
		}
	case "m":
		if sel != nil {
			b.startPrompt(moving, "move to [machine:]dir: ", sel.s.Cwd)
		}
	case "M":
		return b.mergeMarked()
	case "r":
		if sel != nil && b.e.model != nil {
			sel.working, sel.err = true, ""
			s := sel.s
			return b, func() tea.Msg {
				sum, err := b.e.summarize(b.ctx, s)
				if err != nil {
					return evMsg{Event: "error", Key: s.Key(), Message: err.Error()}
				}
				return evMsg{Event: "summary", Key: s.Key(), Summary: &sum}
			}
		}
	}
	return b, nil
}

func (b *browser) accountName() string {
	if b.account < 0 {
		return ""
	}
	return b.accounts[b.account].Name
}

func (b *browser) mergeMarked() (tea.Model, tea.Cmd) {
	var list []sessions.Session
	for _, it := range b.items {
		if b.marked[it.s.Key()] {
			list = append(list, it.s)
		}
	}
	if len(list) < 2 {
		b.status = "mark two or more sessions with space, then press M"
		return b, nil
	}
	if b.e.model == nil {
		b.status = "merge needs a summary model"
		return b, nil
	}
	acct := b.accountName()
	b.after = func() error { return b.e.merge(context.Background(), list, acct, "") }
	return b, tea.Quit
}

func (b *browser) startPrompt(m mode, label, value string) {
	b.mode = m
	b.input.Prompt = label
	b.input.SetValue(value)
	b.input.CursorEnd()
	b.input.Focus()
}

func (b *browser) prompt(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	sel := b.selected()
	if b.mode == confirming {
		b.mode = normal
		if k.String() != "y" || sel == nil {
			return b, nil
		}
		s := sel.s
		return b, func() tea.Msg {
			err := b.e.remove(b.ctx, s)
			if err != nil {
				return doneMsg{err: err}
			}
			return doneMsg{status: "trashed " + s.ID[:8], drop: s.Key()}
		}
	}

	switch k.String() {
	case "esc":
		if b.mode == filtering {
			b.filter = ""
			b.refilter()
		}
		b.mode = normal
		return b, nil
	case "enter":
		value := strings.TrimSpace(b.input.Value())
		m := b.mode
		b.mode = normal
		if m == filtering {
			return b, nil
		}
		if sel == nil || value == "" {
			return b, nil
		}
		return b, b.move(sel.s, value)
	}
	var cmd tea.Cmd
	b.input, cmd = b.input.Update(k)
	if b.mode == filtering {
		b.filter = b.input.Value()
		b.refilter()
	}
	return b, cmd
}

func (b *browser) move(s sessions.Session, target string) tea.Cmd {
	machine, dir := s.Machine, target
	if name, rest, ok := strings.Cut(target, ":"); ok {
		if _, known := b.e.machine(name); known || name == b.e.host {
			machine, dir = name, rest
		}
	}
	dir, err := b.e.targetDir(s, machine, dir)
	if err != nil {
		return func() tea.Msg { return doneMsg{err: err} }
	}
	return func() tea.Msg {
		if machine != s.Machine {
			if err := b.e.transfer(b.ctx, s, machine, dir); err != nil {
				return doneMsg{err: err}
			}
			if err := b.e.remove(b.ctx, s); err != nil {
				return doneMsg{err: fmt.Errorf("copied, but the original was not removed: %w", err)}
			}
			return doneMsg{status: "moved " + s.ID[:8] + " to " + machine, drop: s.Key()}
		}
		if !b.e.isLocal(s) {
			m, _ := b.e.machine(s.Machine)
			if _, err := remoteOutput(b.ctx, m, "sessions", "mv", s.Path, dir); err != nil {
				return doneMsg{err: err}
			}
			return doneMsg{status: "filed under " + dir + "; press q and reopen to refresh", drop: s.Key()}
		}
		moved, err := sessions.Move(s, dir)
		if err != nil {
			return doneMsg{err: err}
		}
		return doneMsg{status: "filed under " + dir, was: s.Key(), update: &moved}
	}
}

func (b *browser) listHeight() int {
	return max(b.height-detailLines-4, 3)
}

func (b *browser) View() string {
	if b.width == 0 {
		return ""
	}
	var out strings.Builder
	out.WriteString(b.header())
	out.WriteString("\n")

	h := b.listHeight()
	if b.cursor < b.top {
		b.top = b.cursor
	}
	if b.cursor >= b.top+h {
		b.top = b.cursor - h + 1
	}
	for i := b.top; i < b.top+h; i++ {
		if i < len(b.view) {
			out.WriteString(b.line(b.view[i], i == b.cursor))
		}
		out.WriteString("\n")
	}
	out.WriteString(dim.Render(strings.Repeat("─", b.width)))
	out.WriteString("\n")
	out.WriteString(b.detail())
	out.WriteString("\n")
	out.WriteString(b.footer())
	return out.String()
}

func (b *browser) header() string {
	done, pending, bots := 0, 0, 0
	for _, it := range b.items {
		if it.s.Automated {
			bots++
		}
		if it.sum != nil && !it.stale {
			done++
		} else {
			pending++
		}
	}
	model := "summaries off"
	if b.e.model != nil {
		model = b.e.model.Name()
	}
	state := "listing"
	if b.listed {
		state = "summarizing"
	}
	if b.done || b.e.model == nil {
		state = "ready"
	}
	acct := "auto"
	if b.account >= 0 {
		acct = b.accounts[b.account].Name
	}
	left := head.Render(fmt.Sprintf("Sessions %d", len(b.view)))
	if bots > 0 && !b.showBots {
		left += dim.Render(fmt.Sprintf(" (+%d automated, h shows)", bots))
	}
	info := dim.Render(fmt.Sprintf("  %s · %d summarized, %d to go · %s · open as %s", state, done, pending, model, acct))
	return truncateWidth(left+info, b.width)
}

func (b *browser) line(it *item, current bool) string {
	marker := "  "
	if b.marked[it.s.Key()] {
		marker = mark.Render("• ")
	}
	text := fmt.Sprintf("%-5s %-12s %-30s %s", ago(it.s.ModTime), clipEnd(it.s.Machine, 12), clipRunes(shortDir(it.s.Cwd), 30), it.title())
	text = truncateWidth(text, b.width-5)
	if current {
		text = pick.Render(text)
	}
	return marker + it.glyph() + " " + text
}

func (b *browser) detail() string {
	it := b.selected()
	if it == nil {
		return strings.Repeat("\n", detailLines-1)
	}
	s := it.s
	lines := []string{head.Render(it.title())}
	meta := fmt.Sprintf("%s · %s · branch %s · %d prompts · %d subagents · %s · %s", s.Machine, shortDir(s.Cwd), orDash(s.Branch), s.Prompts, s.Subagents, humanSize(s.Size), s.ID)
	lines = append(lines, dim.Render(truncateWidth(meta, b.width)))
	if len(s.Accounts) == 0 && b.e.isLocal(s) {
		lines = append(lines, working.Render(truncateWidth("from a store outside your accounts: "+sessions.Printable(shortDir(s.Store)), b.width)))
	}
	switch {
	case it.sum != nil:
		status := fmt.Sprintf("%s · by %s, %d parts", it.sum.Status, it.sum.Model, it.sum.Parts)
		if it.stale {
			status += " · older summary, session changed since"
		}
		lines = append(lines, dim.Render(status))
		lines = append(lines, wrap(it.sum.Text, b.width)...)
	case it.err != "":
		lines = append(lines, bad.Render(truncateWidth(it.err, b.width)))
	default:
		lines = append(lines, dim.Render("waiting for a summary · first prompt:"))
		lines = append(lines, wrap(s.FirstPrompt, b.width)...)
	}
	for len(lines) < detailLines {
		lines = append(lines, "")
	}
	return strings.Join(lines[:detailLines], "\n")
}

func (b *browser) footer() string {
	if b.mode != normal {
		return b.input.View()
	}
	if b.status != "" {
		return truncateWidth(b.status, b.width)
	}
	return dim.Render(truncateWidth("enter open · w new window · a account · space mark · M merge · m move · d trash · r resummarize · h automated · / filter · q quit", b.width))
}

func wrap(s string, width int) []string {
	if width < 10 {
		return []string{s}
	}
	return strings.Split(lipgloss.NewStyle().Width(width).Render(s), "\n")
}

func truncateWidth(s string, n int) string {
	if n <= 0 {
		return s
	}
	return ansi.Truncate(s, n, "…")
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
