package main

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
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
	confirmingOpen
	previewing
	creating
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

type previewMsg struct {
	key  string
	text string
	err  error
}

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
	inbox    bool
	sortBy   int
	tmuxTop  bool
	pending  func() (tea.Model, tea.Cmd)
	target   *sessions.Session
	preview  viewport.Model
	pvTitle  string
	pvKey    string
	scroll   int
	tickGen  int
	listed   bool
	done     bool
	form     *placeForm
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
		accounts: e.accounts(), account: -1, input: textinput.New(), hover: -1, tmuxTop: true,
	}
	if modelErr != nil {
		b.status = "summaries off: " + modelErr.Error()
	}
	p := tea.NewProgram(b, tea.WithAltScreen(), tea.WithMouseAllMotion())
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
		b.preview.Width, b.preview.Height = msg.Width, max(msg.Height-1, 3)
	case evMsg:
		b.event(sessionEvent(msg))
	case doneMsg:
		b.finish(msg)
	case tea.KeyMsg:
		return b.key(msg)
	case tea.MouseMsg:
		return b.mouse(msg)
	case previewMsg:
		if b.mode != previewing || msg.key != b.pvKey {
			return b, nil
		}
		if msg.err != nil {
			b.preview.SetContent(bad.Render(msg.err.Error()))
			return b, nil
		}
		b.preview.SetContent(renderTranscript(sessions.Printable(msg.text), b.width))
		b.preview.GotoBottom()
		return b, nil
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
	if b.mode == previewing {
		var cmd tea.Cmd
		b.preview, cmd = b.preview.Update(m)
		return b, cmd
	}
	if b.mode != normal {
		return b, nil
	}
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

func (b *browser) openPreview(it *item) tea.Cmd {
	b.mode = previewing
	b.pvTitle, b.pvKey = it.title(), it.s.Key()
	b.preview = viewport.New(b.width, max(b.height-1, 3))
	b.preview.SetContent(dim.Render("reading the transcript…"))
	s := it.s
	return func() tea.Msg {
		text, err := b.e.transcript(b.ctx, s)
		return previewMsg{key: s.Key(), text: text, err: err}
	}
}

func (b *browser) previewKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc", "q", "t":
		b.mode = normal
		return b, nil
	case "g", "home":
		b.preview.GotoTop()
		return b, nil
	case "G", "end":
		b.preview.GotoBottom()
		return b, nil
	case "ctrl+c":
		return b, tea.Quit
	}
	var cmd tea.Cmd
	b.preview, cmd = b.preview.Update(k)
	return b, cmd
}

// renderTranscript colors a condensed transcript for reading: who is
// speaking stands out, tool calls recede.
func renderTranscript(text string, width int) string {
	var out []string
	you := lipgloss.NewStyle().Foreground(lipgloss.Color("12")).Bold(true)
	claude := lipgloss.NewStyle().Foreground(lipgloss.Color("2")).Bold(true)
	body := max(width-4, 10)
	for ln := range strings.SplitSeq(text, "\n") {
		switch {
		case strings.HasPrefix(ln, "User: "):
			out = append(out, "", you.Render("You"))
			out = append(out, indent(wrap(strings.TrimPrefix(ln, "User: "), body), 1<<20)...)
		case strings.HasPrefix(ln, "Claude: "):
			out = append(out, "", claude.Render("Claude"))
			out = append(out, indent(wrap(strings.TrimPrefix(ln, "Claude: "), body), 1<<20)...)
		case strings.HasPrefix(ln, "  "):
			out = append(out, indent(wrap(strings.TrimPrefix(ln, "  "), body), 1<<20)...)
		case ln != "":
			out = append(out, dim.Render("  "+truncateWidth(ln, width-2)))
		}
	}
	return strings.Join(out, "\n")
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
			b.refilter()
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

var sortModes = []string{"recent", "project", "machine", "size"}

func (b *browser) order(x, y *item) int {
	if b.tmuxTop {
		if c := cmp.Compare(inTmux(y), inTmux(x)); c != 0 {
			return c
		}
	}
	recent := y.s.ModTime.Compare(x.s.ModTime)
	switch sortModes[b.sortBy] {
	case "project":
		if c := strings.Compare(x.s.Cwd, y.s.Cwd); c != 0 {
			return c
		}
	case "machine":
		if c := strings.Compare(x.s.Machine, y.s.Machine); c != 0 {
			return c
		}
	case "size":
		if c := cmp.Compare(y.s.Size, x.s.Size); c != 0 {
			return c
		}
	}
	return recent
}

func inTmux(it *item) int {
	if it.s.Live != nil && it.s.Live.Tmux != "" {
		return 1
	}
	return 0
}

// waiting reports a session that is waiting on the user: open in claude
// and idle, or closed with Claude having the last word on unfinished work.
func waiting(it *item) bool {
	if it.s.Live != nil {
		return it.s.Live.Status == "idle"
	}
	unfinished := it.sum != nil && (it.sum.Status == "in progress" || it.sum.Status == "blocked")
	return unfinished && it.s.LastReplyAt.After(it.s.LastPromptAt)
}

func (b *browser) refilter() {
	b.hover = -1
	b.tickGen++
	slices.SortStableFunc(b.items, b.order)
	var cur string
	if sel := b.selected(); sel != nil {
		cur = sel.s.Key()
	}
	b.view = b.view[:0]
	scores := map[*item]int{}
	for _, it := range b.items {
		it.hl = nil
		if it.s.Automated && !b.showBots || b.inbox && !waiting(it) {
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
	if b.mode == normal && k.Type == tea.KeyRunes && len(k.Runes) > 1 && !k.Paste {
		var cmds []tea.Cmd
		for _, r := range k.Runes {
			_, cmd := b.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
			cmds = append(cmds, cmd)
		}
		return b, tea.Batch(cmds...)
	}
	if b.mode == previewing {
		return b.previewKey(k)
	}
	if b.mode == creating {
		return b.formKey(k)
	}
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
			return b.guardOpen(s, false, func(force bool) (tea.Model, tea.Cmd) {
				b.after = func() error { return b.e.open(context.Background(), s, acct, force) }
				return b, tea.Quit
			})
		}
	case "w":
		if sel != nil {
			s, acct := sel.s, b.accountName()
			return b.guardOpen(s, true, func(force bool) (tea.Model, tea.Cmd) {
				return b, func() tea.Msg {
					return doneMsg{status: "opened " + s.ID[:8] + " in a new window", err: b.e.openWindow(s, acct, force)}
				}
			})
		}
	case "n":
		b.startNewForm()
	case "i":
		b.inbox = !b.inbox
		b.refilter()
	case "o":
		b.tmuxTop = !b.tmuxTop
		b.refilter()
	case "s":
		b.sortBy = (b.sortBy + 1) % len(sortModes)
		b.refilter()
	case "t":
		if sel != nil {
			return b, b.openPreview(sel)
		}
	case "d":
		if sel != nil {
			b.target = &sel.s
			b.startPrompt(confirming, "trash \""+sel.title()+"\"? y/n ", "")
		}
	case "m":
		if sel != nil {
			b.target = &sel.s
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

// guardOpen runs open at once for a closed session, attaches to the tmux
// session one is already running in (here, or in a new window), and asks
// first for one open in a claude outside tmux.
func (b *browser) guardOpen(s sessions.Session, window bool, open func(force bool) (tea.Model, tea.Cmd)) (tea.Model, tea.Cmd) {
	if s.Live == nil || !b.e.isLocal(s) && s.Live.Tmux != "" {
		return open(false)
	}
	if name, ok := b.e.liveTmux(s); ok {
		if window {
			return b, func() tea.Msg {
				return doneMsg{status: "attached " + s.ID[:8] + " in a new window", err: attachTmuxWindow(name)}
			}
		}
		b.after = func() error { return attachTmux(name) }
		return b, tea.Quit
	}
	b.pending = func() (tea.Model, tea.Cmd) { return open(true) }
	b.startPrompt(confirmingOpen, fmt.Sprintf("already open in claude (pid %d, %s); open a second copy anyway? y/n ", s.Live.PID, s.Live.Status), "")
	return b, nil
}

// prompt handles keys while a prompt is open. Trash and move act on the
// session that was selected when the prompt opened, kept in b.target, not
// whatever row the cursor is on now.
func (b *browser) prompt(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	if b.mode == confirmingOpen {
		b.mode = normal
		open := b.pending
		b.pending = nil
		if k.String() != "y" || open == nil {
			return b, nil
		}
		return open()
	}
	if b.mode == confirming {
		b.mode = normal
		target := b.target
		b.target = nil
		if k.String() != "y" || target == nil {
			return b, nil
		}
		s := *target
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
		b.mode, b.target = normal, nil
		return b, nil
	case "enter":
		value := strings.TrimSpace(b.input.Value())
		m, target := b.mode, b.target
		b.mode, b.target = normal, nil
		if m == filtering || target == nil || value == "" {
			return b, nil
		}
		return b, b.move(*target, value)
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
		if err := b.e.checkClosed(s); err != nil {
			return doneMsg{err: err}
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
	if b.mode == previewing {
		top := accent.Render(b.pvTitle) + dim.Render(fmt.Sprintf("  %d%%  ·  j/k pgup/pgdn g/G scroll · t or esc close", int(b.preview.ScrollPercent()*100)))
		return truncateWidth(top, b.width) + "\n" + b.preview.View()
	}
	if b.mode == creating {
		return b.formView()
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
	waits, open := 0, 0
	for _, it := range b.items {
		if it.s.Automated && !b.showBots {
			continue
		}
		if waiting(it) {
			waits++
		}
		if it.s.Live != nil {
			open++
		}
	}
	extra := ""
	if b.inbox {
		extra = " · inbox"
	}
	if b.tmuxTop {
		extra += " · tmux first"
	}
	left += "  " + working.Render(fmt.Sprintf("%d waiting on you", waits)) + dim.Render(fmt.Sprintf(" · %d open%s", open, extra))
	info := dim.Render(fmt.Sprintf("  ·  %s · %d summarized, %d to go · %s · open as %s · sort %s", state, done, pending, model, acct, sortModes[b.sortBy]))
	return truncateWidth(left+info, b.width)
}

// columns are the widths and start of each list column. The machine
// column fits the longest machine name; the directory column takes a
// third of what is left, and the title the rest.
type columns struct {
	machine, dir, dirX int
}

const (
	rowPrefix  = 6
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
	if sortModes[b.sortBy] == "project" && b.filter == "" && i > b.top && b.view[i-1].s.Cwd == it.s.Cwd {
		dir = label.Render("  〃")
	}
	if i == b.hover {
		dir = marquee(shortDir(it.s.Cwd), c.dir, b.scroll)
	}
	lead := fmt.Sprintf("%-*s%-*s%-*s %s ", timeWidth, since(it.s.LastPromptAt), timeWidth, since(it.s.LastReplyAt),
		c.machine, clipEnd(it.s.Machine, c.machine), padRight(dir, c.dir))
	base := lipgloss.NewStyle()
	if i == b.cursor {
		base = pick
	}
	titleStyle := base
	if waiting(it) {
		titleStyle = base.Foreground(lipgloss.Color("3"))
	}
	text := base.Render(lead) + highlight(it.title(), it.hl, titleStyle)
	return marker + it.glyph() + " " + liveCell(it) + truncateWidth(text, b.width-rowPrefix)
}

var liveStyles = map[string]lipgloss.Style{
	"busy":  lipgloss.NewStyle().Foreground(lipgloss.Color("12")),
	"idle":  lipgloss.NewStyle().Foreground(lipgloss.Color("3")),
	"shell": lipgloss.NewStyle().Foreground(lipgloss.Color("5")),
}

func liveCell(it *item) string {
	if it.s.Live == nil {
		return "  "
	}
	st, ok := liveStyles[it.s.Live.Status]
	if !ok {
		st = good
	}
	return st.Render("●") + " "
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
	if s.Live != nil {
		lines = append(lines, liveCell(it)+truncateWidth(fmt.Sprintf("open in claude: pid %d, %s", s.Live.PID, s.Live.Status), w-2))
	}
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
	return dim.Render(truncateWidth("enter open · n new · w window · t transcript · / search · i inbox · s sort · o tmux first · a account · space mark · M merge · m move · d trash · r redo · h automated · q quit", b.width))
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
