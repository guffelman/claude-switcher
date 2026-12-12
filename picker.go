package main

import (
	"cmp"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

type pickRow struct {
	name    string
	number  int
	alias   bool
	profile Profile
}

func (r pickRow) account() string {
	if r.profile.Account == nil {
		return ""
	}
	return r.profile.Account.Name
}

type pickResult struct {
	action string // launch, login, logout, edit or "" to quit
	name   string
	mux    string
}

type loginsMsg map[string]Login

// picker is the `claude` menu: every account and alias with its login state.
type picker struct {
	cfg      *Config
	home     string
	rows     []pickRow
	shown    []int
	cursor   int
	filter   textinput.Model
	logins   map[string]Login
	checking bool
	fetch    func() map[string]Login
	mux      map[string]string
	confirm  string
	status   string
	result   pickResult
	done     bool
	width    int
	now      func() time.Time
}

func newPicker(cfg *Config, home string, logins map[string]Login, fetch func() map[string]Login) *picker {
	ti := textinput.New()
	ti.Prompt = "› "
	ti.Placeholder = "type a name, alias or email"
	ti.Focus()
	p := &picker{cfg: cfg, home: home, filter: ti, logins: logins, fetch: fetch, mux: map[string]string{}, width: 100, now: time.Now}
	add := func(name string, number int, alias bool) {
		if prof, err := cfg.Profile(name); err == nil {
			p.rows = append(p.rows, pickRow{name: name, number: number, alias: alias, profile: prof})
		}
	}
	for i, a := range cfg.Accounts {
		add(a.Name, i+1, false)
		for _, al := range cfg.Aliases {
			if al.Account == a.Name {
				add(al.Name, 0, true)
			}
		}
	}
	for _, al := range cfg.Aliases {
		if al.Account == "" {
			add(al.Name, 0, true)
		}
	}
	p.refilter()
	return p
}

func (p *picker) Init() tea.Cmd {
	return p.refresh()
}

func (p *picker) refresh() tea.Cmd {
	if p.fetch == nil {
		return nil
	}
	p.checking = true
	return func() tea.Msg { return loginsMsg(p.fetch()) }
}

func (p *picker) rowText(r pickRow) string {
	l := p.logins[r.account()]
	return strings.ToLower(strings.Join([]string{r.name, r.account(), l.Email, r.profile.Backend.Name, r.profile.Model}, " "))
}

func (p *picker) refilter() {
	q := strings.ToLower(strings.TrimSpace(p.filter.Value()))
	p.shown = p.shown[:0]
	type hit struct{ i, score int }
	var hits []hit
	for i, r := range p.rows {
		if q == "" {
			p.shown = append(p.shown, i)
			continue
		}
		score, _, ok := fuzzyMatch(q, p.rowText(r))
		switch {
		case r.name == q || strconv.Itoa(r.number) == q:
			score, ok = score+2000, true
		case strings.HasPrefix(r.name, q):
			score += 1000
		}
		if ok {
			hits = append(hits, hit{i, score})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return b.score - a.score })
	for _, h := range hits {
		p.shown = append(p.shown, h.i)
	}
	p.cursor = min(p.cursor, max(len(p.shown)-1, 0))
}

func (p *picker) selected() *pickRow {
	if len(p.shown) == 0 {
		return nil
	}
	return &p.rows[p.shown[p.cursor]]
}

func (p *picker) muxOf(r pickRow) string {
	return cmp.Or(p.mux[r.name], r.profile.Mux)
}

func (p *picker) finish(action string) tea.Cmd {
	r := p.selected()
	if r == nil {
		return nil
	}
	p.result = pickResult{action: action, name: r.name, mux: p.mux[r.name]}
	p.done = true
	return tea.Quit
}

func (p *picker) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		p.width = msg.Width
	case loginsMsg:
		p.logins, p.checking = msg, false
		saveLogins(loginsPath(), msg)
	case tea.KeyMsg:
		return p, p.key(msg)
	}
	return p, nil
}

func (p *picker) key(k tea.KeyMsg) tea.Cmd {
	if p.confirm != "" {
		r := p.selected()
		if k.String() == "y" && r != nil {
			return p.finish(p.confirm)
		}
		p.confirm, p.status = "", ""
		return nil
	}
	p.status = ""
	switch k.String() {
	case "ctrl+c":
		p.done = true
		return tea.Quit
	case "esc":
		if p.filter.Value() != "" {
			p.filter.SetValue("")
			p.refilter()
			return nil
		}
		p.done = true
		return tea.Quit
	case "up", "ctrl+p":
		p.cursor = max(p.cursor-1, 0)
	case "down", "ctrl+n":
		p.cursor = min(p.cursor+1, max(len(p.shown)-1, 0))
	case "enter":
		return p.finish("launch")
	case "tab", "shift+tab":
		if r := p.selected(); r != nil {
			step := 1
			if k.String() == "shift+tab" {
				step = len(muxes) - 1
			}
			i := slices.Index(muxes, p.muxOf(*r))
			p.mux[r.name] = muxes[(i+step)%len(muxes)]
			if p.mux[r.name] == r.profile.Mux {
				delete(p.mux, r.name)
			}
		}
	case "ctrl+l", "ctrl+o":
		r := p.selected()
		if r == nil || r.account() == "" {
			p.status = "this profile has no Claude account"
			return nil
		}
		if k.String() == "ctrl+l" {
			return p.finish("login")
		}
		p.confirm = "logout"
		p.status = fmt.Sprintf("log %s out? y/n", r.account())
	case "ctrl+e":
		if r := p.selected(); r != nil && r.alias {
			return p.finish("edit")
		}
		p.status = "only aliases can be edited here; accounts use claude-switcher add/remove"
	case "ctrl+r":
		return p.refresh()
	default:
		before := p.filter.Value()
		p.filter, _ = p.filter.Update(k)
		if p.filter.Value() != before {
			p.cursor = 0
			p.refilter()
		}
	}
	return nil
}

func (p *picker) View() string {
	if p.done {
		return ""
	}
	var b strings.Builder
	head := accent.Render("claude") + dim.Render("  choose an account or alias")
	if p.checking {
		head += working.Render("  · checking logins...")
	}
	b.WriteString(head + "\n" + p.filter.View() + "\n\n")
	for row, i := range p.shown {
		b.WriteString(p.line(p.rows[i], row == p.cursor) + "\n")
	}
	if len(p.shown) == 0 {
		b.WriteString(dim.Render("  nothing matches") + "\n")
	}
	b.WriteString("\n" + p.detail() + "\n")
	if p.status != "" {
		b.WriteString(working.Render(p.status) + "\n")
	} else {
		b.WriteString(dim.Render(truncateWidth("enter launch · tab multiplexer · ctrl+l log in · ctrl+o log out · ctrl+e edit alias · ctrl+r recheck · esc quit", p.width)) + "\n")
	}
	return b.String()
}

func (p *picker) line(r pickRow, sel bool) string {
	num := "  "
	if r.number > 0 {
		num = fmt.Sprintf("%2d", r.number)
	}
	name := padRight(r.name, 14)
	who := ""
	l, known := p.logins[r.account()]
	switch {
	case r.alias && r.account() != "":
		who = "→ " + r.account()
	case r.alias:
		who = "no account"
	default:
		who = cmp.Or(l.Email, r.profile.Account.Label)
	}
	login := ""
	if r.account() != "" && known {
		state, lvl := l.State(p.now())
		login = levelStyle(lvl).Render(padRight(state, 22))
		if r.alias {
			login = dim.Render(padRight(state, 22))
		}
	} else {
		login = padRight("", 22)
	}
	backend := r.profile.Backend.Name
	if r.profile.Model != "" {
		backend += " · " + r.profile.Model
	}
	mux := p.muxOf(r)
	if _, over := p.mux[r.name]; over {
		mux = accent.Render(mux + "*")
	}
	cursor := "  "
	if sel {
		cursor = accent.Render("▌ ")
		name = accent.Render(name)
	} else if r.alias {
		name = dim.Render(name)
	}
	flex := min(max((p.width-56)/2, 12), 32)
	line := cursor + num + "  " + name + " " + padRight(truncateWidth(who, flex), flex) + " " + login + " " + padRight(truncateWidth(backend, flex), flex) + " " + mux
	return truncateWidth(line, p.width)
}

func (p *picker) detail() string {
	r := p.selected()
	if r == nil {
		return "\n"
	}
	first := fields("command", r.name+"claude", "backend", cmp.Or(r.profile.Backend.BaseURL, cmp.Or(r.profile.Backend.Command, "claude")))
	if a := r.profile.Account; a != nil {
		first = fields("command", r.name+"claude", "dir", a.ConfigDir(p.home), "backend", cmp.Or(r.profile.Backend.BaseURL, cmp.Or(r.profile.Backend.Command, "claude")))
	}
	second := dim.Render("no Claude login needed")
	if r.account() != "" {
		l, known := p.logins[r.account()]
		switch {
		case !known:
			second = dim.Render("login not checked yet")
		case !l.LoggedIn && l.Err == "":
			second = bad.Render("not logged in") + dim.Render("  ctrl+l to log in")
		case l.Err != "":
			second = working.Render(l.Err)
		default:
			exp := "never"
			if l.ExpiresAt != nil {
				exp = l.ExpiresAt.Local().Format("Mon Jan 2 15:04")
			}
			state, lvl := l.State(p.now())
			second = fields("login", l.Email, "plan", orDash(l.Plan()), "expires", exp) + "  " + levelStyle(lvl).Render(state)
		}
	}
	return truncateWidth(first, p.width) + "\n" + truncateWidth(second, p.width)
}

// pickAndStart shows the menu, handles login, logout and edits from it, and launches the choice.
func pickAndStart(cfg *Config, path, home string, args []string, log io.Writer) error {
	if skipMenu(cfg, args, isTerminal(os.Stdin) && isTerminal(os.Stdout)) {
		return start(cfg.envProfile(), args, home, log)
	}
	for {
		p := newPicker(cfg, home, loadLogins(loginsPath()), func() map[string]Login { return fetchLogins(cfg, home) })
		if _, err := tea.NewProgram(p, tea.WithOutput(os.Stderr)).Run(); err != nil {
			return err
		}
		res := p.result
		switch res.action {
		case "":
			return nil
		case "launch":
			prof, err := cfg.Profile(res.name)
			if err != nil {
				return err
			}
			if res.mux != "" {
				prof.Mux, prof.MuxSet = res.mux, true
			}
			return start(prof, args, home, log)
		case "login", "logout":
			prof, _ := cfg.Profile(res.name)
			if err := authCmd(cfg, home, res.action, []string{prof.Account.Name}); err != nil {
				fmt.Fprintln(log, "claude-switcher:", err)
			}
		case "edit":
			if err := addOrEdit(cfg, path, home, "edit", res.name, map[string]string{}, log); err != nil {
				fmt.Fprintln(log, "claude-switcher:", err)
			}
		}
	}
}
