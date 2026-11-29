package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/guffelman/claude-switcher/sessions"
	"github.com/guffelman/claude-switcher/summary"
)

type item struct {
	hl      []int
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

const (
	detailLines  = 13
	listTop      = 2
	marqueeEvery = 120 * time.Millisecond
	marqueeGap   = "   ·   "
)

var (
	dim     = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	good    = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	bad     = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	working = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	head    = lipgloss.NewStyle().Bold(true)
	pick    = lipgloss.NewStyle().Reverse(true)
	mark    = lipgloss.NewStyle().Foreground(lipgloss.Color("5"))
	accent  = lipgloss.NewStyle().Foreground(lipgloss.Color("12")).Bold(true)
	label   = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	section = lipgloss.NewStyle().Foreground(lipgloss.Color("12")).Bold(true)
)

var statusStyles = map[string]lipgloss.Style{
	"done":        lipgloss.NewStyle().Foreground(lipgloss.Color("0")).Background(lipgloss.Color("2")),
	"in progress": lipgloss.NewStyle().Foreground(lipgloss.Color("0")).Background(lipgloss.Color("3")),
	"blocked":     lipgloss.NewStyle().Foreground(lipgloss.Color("15")).Background(lipgloss.Color("1")),
}

type marqueeMsg int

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
	hover    int
	scroll   int
	tickGen  int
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
		accounts: e.accounts(), account: -1, input: textinput.New(), hover: -1,
	}
	if modelErr != nil {
		b.status = "summaries off: " + modelErr.Error()
	}
	p := tea.NewProgram(b, tea.WithAltScreen(), tea.WithMouseCellMotion())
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
	case tea.MouseMsg:
		return b.mouse(msg)
	case marqueeMsg:
		if int(msg) != b.tickGen || b.hover < 0 {
			return b, nil
		}
		b.scroll++
		return b, b.tick()
	}
	return b, nil
}

// mouse selects rows on click, scrolls on the wheel, and scrolls the full
// path of the row under the pointer when it is too long for its column.
func (b *browser) mouse(m tea.MouseMsg) (tea.Model, tea.Cmd) {
	row := b.top + m.Y - listTop
	onRow := m.Y >= listTop && m.Y < listTop+b.listHeight() && row < len(b.view)
	switch {
	case m.Button == tea.MouseButtonWheelUp:
		b.cursor = max(b.cursor-3, 0)
	case m.Button == tea.MouseButtonWheelDown:
		b.cursor = min(b.cursor+3, max(len(b.view)-1, 0))
	case m.Action == tea.MouseActionPress && m.Button == tea.MouseButtonLeft && onRow:
		b.cursor = row
	}

	c := b.columns()
	hover := -1
	if onRow && m.X >= c.dirX && m.X < c.dirX+c.dir && lipgloss.Width(shortDir(b.view[row].s.Cwd)) > c.dir {
		hover = row
	}
	if hover == b.hover {
		return b, nil
	}
	b.hover, b.scroll = hover, 0
	b.tickGen++
	if hover < 0 {
		return b, nil
	}
	return b, b.tick()
}

func (b *browser) tick() tea.Cmd {
	gen := b.tickGen
	return tea.Tick(marqueeEvery, func(time.Time) tea.Msg { return marqueeMsg(gen) })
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
	scores := map[*item]int{}
	for _, it := range b.items {
		it.hl = nil
		if it.s.Automated && !b.showBots {
			continue
		}
		if strings.TrimSpace(b.filter) == "" {
			b.view = append(b.view, it)
			continue
		}
		if score, pos, ok := searchScore(it, b.filter); ok {
			it.hl, scores[it] = pos, score
			b.view = append(b.view, it)
		}
	}
	slices.SortStableFunc(b.view, func(x, y *item) int { return scores[y] - scores[x] })
	if b.mode == filtering {
		b.cursor = 0
		return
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
				sum, err := b.e.summarize(b.ctx, s, true)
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
	return max(b.height-detailLines-5, 3)
}

func (b *browser) View() string {
	if b.width == 0 {
		return ""
	}
	var out strings.Builder
	out.WriteString(b.header())
	out.WriteString("\n")
	out.WriteString(b.columnHeader())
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
			out.WriteString(b.line(i))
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
		if it.sum != nil && !it.stale && it.sum.Recent != "" {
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

// columns are the widths and start of each list column. The machine
// column fits the longest machine name; the directory column takes a
// third of what is left, and the title the rest.
type columns struct {
	machine, dir, dirX int
}

const (
	rowPrefix  = 4
	timeWidth  = 8
	maxMachine = 28
)

func (b *browser) columns() columns {
	machine := len("machine")
	for _, it := range b.view {
		machine = max(machine, lipgloss.Width(it.s.Machine))
	}
	machine = min(machine, maxMachine)
	fixed := rowPrefix + 2*timeWidth + machine + 1
	dir := min(max((b.width-fixed)/3, 16), 48)
	return columns{machine: machine, dir: dir, dirX: fixed}
}

func (b *browser) columnHeader() string {
	c := b.columns()
	text := fmt.Sprintf("%*s%-*s%-*s%-*s %-*s %s", rowPrefix, "", timeWidth, "you", timeWidth, "claude", c.machine, "machine", c.dir, "directory", "session")
	return label.Render(truncateWidth(text, b.width))
}

func (b *browser) line(i int) string {
	it := b.view[i]
	c := b.columns()
	marker := "  "
	if b.marked[it.s.Key()] {
		marker = mark.Render("• ")
	}
	dir := compactPath(shortDir(it.s.Cwd), c.dir)
	if i == b.hover {
		dir = marquee(shortDir(it.s.Cwd), c.dir, b.scroll)
	}
	lead := fmt.Sprintf("%-*s%-*s%-*s %s ", timeWidth, since(it.s.LastPromptAt), timeWidth, since(it.s.LastReplyAt),
		c.machine, clipEnd(it.s.Machine, c.machine), padRight(dir, c.dir))
	base := lipgloss.NewStyle()
	if i == b.cursor {
		base = pick
	}
	text := base.Render(lead) + highlight(it.title(), it.hl, base)
	return marker + it.glyph() + " " + truncateWidth(text, b.width-rowPrefix)
}

// highlight renders text in base, with the runes at pos picked out.
func highlight(text string, pos []int, base lipgloss.Style) string {
	if len(pos) == 0 {
		return base.Render(text)
	}
	hit := map[int]bool{}
	for _, p := range pos {
		hit[p] = true
	}
	strong := base.Foreground(lipgloss.Color("11")).Bold(true)
	var out strings.Builder
	runes := []rune(text)
	for start := 0; start < len(runes); {
		end := start
		for end < len(runes) && hit[end] == hit[start] {
			end++
		}
		style := base
		if hit[start] {
			style = strong
		}
		out.WriteString(style.Render(string(runes[start:end])))
		start = end
	}
	return out.String()
}

func since(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return ago(t)
}

// compactPath fits a path into width by dropping whole leading folders,
// so the end of the path, the part that names the project, stays readable.
func compactPath(p string, width int) string {
	if lipgloss.Width(p) <= width {
		return p
	}
	parts := strings.Split(p, "/")
	for i := 1; i < len(parts); i++ {
		short := "…/" + strings.Join(parts[i:], "/")
		if lipgloss.Width(short) <= width {
			return short
		}
	}
	return clipRunes(p, width)
}

// marquee shows a width-wide window onto p that moves step characters
// along, wrapping around, so a long path can be read in a narrow column.
func marquee(p string, width, step int) string {
	loop := []rune(p + marqueeGap)
	start := step % len(loop)
	out := make([]rune, 0, width)
	for i := 0; len(out) < width; i++ {
		out = append(out, loop[(start+i)%len(loop)])
	}
	return string(out)
}

func padRight(s string, width int) string {
	return s + strings.Repeat(" ", max(width-lipgloss.Width(s), 0))
}

func (b *browser) detail() string {
	it := b.selected()
	if it == nil {
		return strings.Repeat("\n", detailLines-1)
	}
	s := it.s
	w := b.width

	title := accent.Render(it.title())
	if it.sum != nil {
		title += "  " + badge(it.sum.Status)
	}
	lines := []string{truncateWidth(title, w)}
	lines = append(lines, truncateWidth(fields(
		"machine", s.Machine, "dir", shortDir(s.Cwd), "branch", orDash(s.Branch)), w))
	lines = append(lines, truncateWidth(fields(
		"you", since(s.LastPromptAt)+" ago", "claude", since(s.LastReplyAt)+" ago",
		"started", s.Started.Local().Format("Jan 2 15:04"), "prompts", fmt.Sprint(s.Prompts),
		"subagents", fmt.Sprint(s.Subagents), "size", humanSize(s.Size), "id", s.ID[:8]), w))
	if len(s.Accounts) == 0 && b.e.isLocal(s) {
		lines = append(lines, working.Render(truncateWidth("from a store outside your accounts: "+sessions.Printable(shortDir(s.Store)), w)))
	}

	switch {
	case it.sum != nil:
		note := fmt.Sprintf("by %s, %d parts", it.sum.Model, it.sum.Parts)
		if it.stale {
			note += " · session changed since"
		}
		lines = append(lines, "", section.Render("Summary")+"  "+dim.Render(note))
		lines = append(lines, indent(wrap(it.sum.Text, w-2), 4)...)
		lines = append(lines, "", section.Render("Recently"))
		recent := it.sum.Recent
		if recent == "" {
			recent = dim.Render("on its way")
		}
		lines = append(lines, indent(wrap(recent, w-2), 3)...)
	case it.err != "":
		lines = append(lines, "", bad.Render(truncateWidth(it.err, w)))
	default:
		lines = append(lines, "", section.Render("First prompt")+"  "+dim.Render("waiting for a summary"))
		lines = append(lines, indent(wrap(s.FirstPrompt, w-2), 4)...)
	}
	for len(lines) < detailLines {
		lines = append(lines, "")
	}
	return strings.Join(lines[:detailLines], "\n")
}

func badge(status string) string {
	st, ok := statusStyles[status]
	if !ok {
		return dim.Render(status)
	}
	return st.Render(" " + status + " ")
}

// fields renders label/value pairs as "label value · label value".
func fields(kv ...string) string {
	var parts []string
	for i := 0; i+1 < len(kv); i += 2 {
		parts = append(parts, label.Render(kv[i])+" "+kv[i+1])
	}
	return strings.Join(parts, label.Render("  ·  "))
}

// indent prefixes each line with two spaces and keeps at most n lines,
// marking the cut with an ellipsis.
func indent(lines []string, n int) []string {
	if len(lines) > n {
		lines = lines[:n]
		lines[n-1] += dim.Render(" …")
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = "  " + l
	}
	return out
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
