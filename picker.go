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
	"github.com/charmbracelet/lipgloss"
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
	safe   bool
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
	safe     map[string]bool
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
	p := &picker{cfg: cfg, home: home, filter: ti, logins: logins, fetch: fetch, mux: map[string]string{}, safe: map[string]bool{}, width: 100, now: time.Now}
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
	p.result = pickResult{action: action, name: r.name, mux: p.mux[r.name], safe: p.safe[r.name]}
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
	case "ctrl+s":
		r := p.selected()
		switch {
		case r == nil:
		case !r.profile.Backend.SkipPermissions || r.profile.Safe:
			p.status = "this profile already asks before actions"
		default:
			p.safe[r.name] = !p.safe[r.name]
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
	title := titleBar.Render(" claude-switcher ")
	right := dim.Render(fmt.Sprintf("%d accounts · %d aliases", len(p.cfg.Accounts), len(p.cfg.Aliases)))
	if p.checking {
		right = working.Render("● checking logins")
	}
	b.WriteString(title + "  " + right + "\n\n")
	b.WriteString(" " + p.filter.View() + "\n\n")
	c := p.cols()
	b.WriteString(dim.Render(truncateWidth("     "+padRight("#", 3)+padRight("NAME", c.name)+padRight("ACCOUNT", c.who)+padRight("LOGIN", c.login)+padRight("BACKEND", c.backend)+"MUX", p.width)) + "\n")
	for row, i := range p.shown {
		b.WriteString(p.line(i, row == p.cursor, c) + "\n")
	}
	if len(p.shown) == 0 {
		b.WriteString(dim.Render("     nothing matches; esc clears the filter") + "\n")
	}
	b.WriteString("\n" + p.detail() + "\n")
	if p.status != "" {
		b.WriteString(" " + working.Render(p.status) + "\n")
	} else {
		b.WriteString(" " + keyHints(p.width-2, "enter", "launch", "tab", "multiplexer", "ctrl+s", "safe", "ctrl+l", "log in", "ctrl+o", "log out", "ctrl+e", "edit alias", "ctrl+r", "recheck", "esc", "quit") + "\n")
	}
	return b.String()
}

type pickCols struct{ name, who, login, backend int }

func (p *picker) cols() pickCols {
	c := pickCols{name: 16, login: 20}
	for _, r := range p.rows {
		c.name = max(c.name, lipgloss.Width(r.name)+5)
	}
	flex := min(max((p.width-5-3-c.name-c.login-8)/2, 12), 34)
	c.who, c.backend = flex, flex
	return c
}

// treeGlyph shows an alias under its account: the last alias of a group gets the closing corner.
func (p *picker) treeGlyph(i int) string {
	r := p.rows[i]
	if !r.alias || r.account() == "" {
		return ""
	}
	if i+1 < len(p.rows) && p.rows[i+1].alias && p.rows[i+1].account() == r.account() {
		return "├ "
	}
	return "└ "
}

func (p *picker) line(i int, sel bool, c pickCols) string {
	r := p.rows[i]
	num := "   "
	if r.number > 0 {
		num = padRight(fmt.Sprintf("%d", r.number), 3)
	}
	name := r.name
	if g := p.treeGlyph(i); g != "" && p.filter.Value() == "" {
		name = dim.Render(g) + name
	}
	l, known := p.logins[r.account()]
	who := ""
	switch {
	case r.alias && r.account() != "":
		who = dim.Render("→ " + r.account())
	case r.alias:
		who = dim.Render("no account")
	default:
		who = cmp.Or(l.Email, r.profile.Account.Label)
	}
	login := ""
	if !r.profile.needsLogin() {
		login = dim.Render("○ not needed")
	} else if r.account() != "" && known {
		state, lvl := l.State(p.now())
		state = strings.TrimPrefix(state, "expires in ")
		if l.LoggedIn && l.ExpiresAt != nil && l.ExpiresAt.After(p.now()) {
			state += " left"
		}
		login = levelStyle(lvl).Render("● ") + state
		if r.alias {
			login = dim.Render("● " + state)
		}
	} else if r.account() != "" {
		login = dim.Render("○ checking")
	}
	backend := r.profile.Backend.Name
	if r.profile.Backend.SkipPermissions {
		if r.profile.Safe || p.safe[r.name] {
			backend += " " + good.Render("safe")
		} else {
			backend += " " + working.Render("no prompts")
		}
	}
	if r.profile.Model != "" {
		backend += dim.Render(" · " + shortModel(r.profile.Model))
	}
	mux := p.muxOf(r)
	if _, over := p.mux[r.name]; over {
		mux = accent.Render(mux + "*")
	} else if mux == "none" {
		mux = dim.Render(mux)
	}
	cursor := "   "
	if sel {
		cursor = accent.Render(" ▌ ")
		name = accent.Render(name)
	} else if r.alias {
		name = label.Render(name)
	}
	line := cursor + "  " + dim.Render(num) + padRight(name, c.name) + padRight(truncateWidth(who, c.who-1), c.who) + padRight(truncateWidth(login, c.login-1), c.login) + padRight(truncateWidth(backend, c.backend-1), c.backend) + mux
	return truncateWidth(line, p.width)
}

// shortModel drops a Hugging Face owner prefix, which is long and rarely what tells models apart.
// needsLogin is false for profiles whose model is served elsewhere, such as a local server.
func (p Profile) needsLogin() bool {
	return p.Account != nil && p.Backend.BaseURL == "" && cmp.Or(p.Backend.Command, "claude") == "claude"
}

func shortModel(m string) string {
	if _, rest, ok := strings.Cut(m, "--"); ok {
		return rest
	}
	return m
}

func (p *picker) detail() string {
	r := p.selected()
	box := detailBox.Width(max(p.width-4, 20))
	if r == nil {
		return box.Render(dim.Render("nothing selected"))
	}
	b := r.profile.Backend
	where := b.Name
	if w := cmp.Or(b.BaseURL, cmp.Or(b.Command, "claude")); w != b.Name {
		where += " (" + w + ")"
	}
	lines := []string{accent.Render(r.name+"claude") + dim.Render("  "+cmp.Or(describe(p.aliasOf(r)), "account "+r.name))}
	first := fields("backend", where, "mux", p.muxOf(*r))
	if r.profile.Model != "" {
		first = fields("backend", where, "model", r.profile.Model, "mux", p.muxOf(*r))
	}
	if b.SkipPermissions {
		prompts := working.Render("skipped") + dim.Render("  ctrl+s keeps them for this launch")
		if r.profile.Safe || p.safe[r.name] {
			prompts = good.Render("on (safe)")
		}
		first += label.Render("  ·  ") + label.Render("prompts") + " " + prompts
	}
	lines = append(lines, first)
	if a := r.profile.Account; a != nil && !r.profile.needsLogin() {
		lines = append(lines, dim.Render("no Claude login needed: the model runs on "+b.Name), fields("dir", a.ConfigDir(p.home)))
	} else if a != nil {
		l, known := p.logins[a.Name]
		var login string
		switch {
		case !known:
			login = dim.Render("login not checked yet")
		case l.Err != "":
			login = working.Render(l.Err)
		case !l.LoggedIn:
			login = bad.Render("not logged in") + dim.Render("  ctrl+l logs in")
		default:
			exp := "never"
			if l.ExpiresAt != nil {
				exp = l.ExpiresAt.Local().Format("Mon Jan 2 15:04")
			}
			state, lvl := l.State(p.now())
			login = fields("login", l.Email, "plan", orDash(l.Plan()), "expires", exp) + "  " + levelStyle(lvl).Render(state)
		}
		lines = append(lines, login, fields("dir", a.ConfigDir(p.home)))
	} else {
		lines = append(lines, dim.Render("no Claude login: runs "+cmp.Or(b.Command, "claude")+" with its own settings"))
	}
	for i := range lines {
		lines[i] = truncateWidth(lines[i], max(p.width-8, 20))
	}
	return box.Render(strings.Join(lines, "\n"))
}

func (p *picker) aliasOf(r *pickRow) Alias {
	if a := p.cfg.alias(r.name); a != nil {
		return *a
	}
	return Alias{}
}

func keyHints(width int, kv ...string) string {
	var parts []string
	for i := 0; i+1 < len(kv); i += 2 {
		parts = append(parts, keyStyle.Render(kv[i])+" "+dim.Render(kv[i+1]))
	}
	return truncateWidth(strings.Join(parts, dim.Render("  ")), width)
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
			prof.Safe = prof.Safe || res.safe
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
