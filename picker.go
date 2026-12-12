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
	number  int
	profile Profile
	aliases []Alias
}

func (r pickRow) name() string { return r.profile.Account.Name }

type pickResult struct {
	action string // launch, login, logout, edit or "" to quit
	name   string // the profile, or the alias typed to launch it
	mux    string
	safe   bool
}

type loginsMsg map[string]Login

// picker is the `claude` menu: one row per profile, with its login, provider and aliases.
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
	ti.Placeholder = "type a profile, alias or email"
	ti.Focus()
	p := &picker{cfg: cfg, home: home, filter: ti, logins: logins, fetch: fetch, mux: map[string]string{}, safe: map[string]bool{}, width: 100, now: time.Now}
	for i, a := range cfg.Accounts {
		prof, err := cfg.Profile(a.Name)
		if err != nil {
			continue
		}
		row := pickRow{number: i + 1, profile: prof}
		for _, al := range cfg.Aliases {
			if al.Profile == a.Name {
				row.aliases = append(row.aliases, al)
			}
		}
		p.rows = append(p.rows, row)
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

func (p *picker) query() string { return strings.ToLower(strings.TrimSpace(p.filter.Value())) }

func (p *picker) rowText(r pickRow) string {
	parts := []string{r.name(), p.logins[r.name()].Email, r.profile.Account.Label, r.profile.Provider.Name, r.profile.Model}
	for _, a := range r.aliases {
		parts = append(parts, a.Name)
	}
	return strings.ToLower(strings.Join(parts, " "))
}

// typedAlias is the alias whose name was typed exactly, if any.
func (p *picker) typedAlias(r pickRow) *Alias {
	q := p.query()
	for i, a := range r.aliases {
		if a.Name == q {
			return &r.aliases[i]
		}
	}
	return nil
}

func (p *picker) refilter() {
	q := p.query()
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
		case r.name() == q || strconv.Itoa(r.number) == q || p.typedAlias(r) != nil:
			score, ok = score+2000, true
		case strings.HasPrefix(r.name(), q):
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
	return cmp.Or(p.mux[r.name()], r.profile.Mux)
}

func (p *picker) finish(action string) tea.Cmd {
	r := p.selected()
	if r == nil {
		return nil
	}
	name := r.name()
	if a := p.typedAlias(*r); a != nil && action == "launch" {
		name = a.Name
	}
	p.result = pickResult{action: action, name: name, mux: p.mux[r.name()], safe: p.safe[r.name()]}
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
		if k.String() == "y" && p.selected() != nil {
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
			p.mux[r.name()] = muxes[(i+step)%len(muxes)]
			if p.mux[r.name()] == r.profile.Mux {
				delete(p.mux, r.name())
			}
		}
	case "ctrl+s":
		if r := p.selected(); r != nil {
			if !r.profile.Provider.SkipPermissions {
				p.status = r.profile.Provider.Name + " already asks before actions"
			} else {
				p.safe[r.name()] = !p.safe[r.name()]
			}
		}
	case "ctrl+l", "ctrl+o":
		r := p.selected()
		if r == nil {
			return nil
		}
		if !r.profile.needsLogin() {
			p.status = r.name() + " runs on " + r.profile.Provider.Name + " and needs no Claude login"
			return nil
		}
		if k.String() == "ctrl+l" {
			return p.finish("login")
		}
		p.confirm = "logout"
		p.status = fmt.Sprintf("log %s out? y/n", r.name())
	case "ctrl+e":
		return p.finish("edit")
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
	right := dim.Render(fmt.Sprintf("%d profiles · %d aliases", len(p.cfg.Accounts), len(p.cfg.Aliases)))
	if p.checking {
		right = working.Render("● checking logins")
	}
	b.WriteString(titleBar.Render(" claude-switcher ") + "  " + right + "\n\n")
	b.WriteString(" " + p.filter.View() + "\n\n")
	c := p.cols()
	head := "     " + padRight("#", 3) + padRight("PROFILE", c.name) + padRight("ACCOUNT", c.who) + padRight("LOGIN", c.login) + padRight("PROVIDER", c.provider) + padRight("MUX", c.mux) + "ALIASES"
	b.WriteString(dim.Render(truncateWidth(head, p.width)) + "\n")
	for row, i := range p.shown {
		b.WriteString(p.line(p.rows[i], row == p.cursor, c) + "\n")
	}
	if len(p.shown) == 0 {
		b.WriteString(dim.Render("     nothing matches; esc clears the filter") + "\n")
	}
	b.WriteString("\n" + p.detail() + "\n")
	if p.status != "" {
		b.WriteString(" " + working.Render(p.status) + "\n")
	} else {
		b.WriteString(" " + keyHints(p.width-2, "enter", "launch", "tab", "multiplexer", "ctrl+s", "safe", "ctrl+e", "edit", "ctrl+l", "log in", "ctrl+o", "log out", "ctrl+r", "recheck", "esc", "quit") + "\n")
	}
	return b.String()
}

type pickCols struct{ name, who, login, provider, mux int }

func (p *picker) cols() pickCols {
	c := pickCols{name: 14, login: 18, mux: 8}
	for _, r := range p.rows {
		c.name = max(c.name, lipgloss.Width(r.name())+3)
	}
	flex := min(max((p.width-5-3-c.name-c.login-c.mux-16)/2, 12), 34)
	c.who, c.provider = flex, flex
	return c
}

func (p *picker) loginCell(r pickRow) string {
	if !r.profile.needsLogin() {
		return dim.Render("○ not needed")
	}
	l, known := p.logins[r.name()]
	if !known {
		return dim.Render("○ checking")
	}
	state, lvl := l.State(p.now())
	state = strings.TrimPrefix(state, "expires in ")
	if l.LoggedIn && l.ExpiresAt != nil && l.ExpiresAt.After(p.now()) {
		state += " left"
	}
	return levelStyle(lvl).Render("● ") + state
}

func (p *picker) providerCell(r pickRow) string {
	s := r.profile.Provider.Name
	if r.profile.Provider.SkipPermissions {
		if p.safe[r.name()] {
			s += " " + good.Render("safe")
		} else {
			s += " " + working.Render("no prompts")
		}
	}
	if r.profile.Model != "" {
		s += dim.Render(" · " + p.cfg.modelLabel(r.profile.Model))
	}
	return s
}

func (p *picker) line(r pickRow, sel bool, c pickCols) string {
	num := padRight(strconv.Itoa(r.number), 3)
	name := r.name()
	who := cmp.Or(p.logins[r.name()].Email, r.profile.Account.Label)
	if !r.profile.needsLogin() {
		who = dim.Render(cmp.Or(r.profile.Account.Label, "-"))
	}
	mux := p.muxOf(r)
	if _, over := p.mux[r.name()]; over {
		mux = accent.Render(mux + "*")
	} else if mux == "none" {
		mux = dim.Render(mux)
	}
	var aliases []string
	typed := p.typedAlias(r)
	for _, a := range r.aliases {
		n := a.Name
		if typed != nil && typed.Name == a.Name {
			n = accent.Render(n)
		}
		aliases = append(aliases, n)
	}
	cursor := "   "
	if sel {
		cursor = accent.Render(" ▌ ")
		name = accent.Render(name)
	}
	line := cursor + "  " + dim.Render(num) + padRight(name, c.name) + padRight(truncateWidth(who, c.who-1), c.who) +
		padRight(p.loginCell(r), c.login) + padRight(truncateWidth(p.providerCell(r), c.provider-1), c.provider) +
		padRight(mux, c.mux) + strings.Join(aliases, dim.Render(", "))
	return truncateWidth(line, p.width)
}

// shortModel drops a Hugging Face owner prefix, which is long and rarely what tells models apart.
func shortModel(m string) string {
	if _, rest, ok := strings.Cut(m, "--"); ok {
		return rest
	}
	return m
}

// needsLogin is false for profiles whose model is served elsewhere, such as a local server.
func (p Profile) needsLogin() bool {
	return p.Account != nil && p.Provider.BaseURL == "" && cmp.Or(p.Provider.Command, "claude") == "claude"
}

func (p *picker) detail() string {
	r := p.selected()
	box := detailBox.Width(max(p.width-4, 20))
	if r == nil {
		return box.Render(dim.Render("nothing selected"))
	}
	b := r.profile.Provider
	where := b.Name
	if w := cmp.Or(b.BaseURL, cmp.Or(b.Command, "claude")); w != b.Name {
		where += " (" + w + ")"
	}
	launch := r.name()
	if a := p.typedAlias(*r); a != nil {
		launch = a.Name
	}
	lines := []string{accent.Render(launch+"claude") + dim.Render("  enter runs it")}
	kv := []string{"provider", where, "model", cmp.Or(r.profile.Model, "default"), "mux", p.muxOf(*r)}
	if b.SkipPermissions {
		prompts := working.Render("skipped") + dim.Render(" (ctrl+s or --safe keeps them)")
		if p.safe[r.name()] {
			prompts = good.Render("on for this launch")
		}
		kv = append(kv, "prompts", prompts)
	}
	lines = append(lines, fields(kv...))
	if !r.profile.needsLogin() {
		lines = append(lines, dim.Render("no Claude login needed"))
	} else {
		l, known := p.logins[r.name()]
		switch {
		case !known:
			lines = append(lines, dim.Render("login not checked yet"))
		case l.Err != "":
			lines = append(lines, working.Render(l.Err))
		case !l.LoggedIn:
			lines = append(lines, bad.Render("not logged in")+dim.Render("  ctrl+l logs in"))
		default:
			exp := "never"
			if l.ExpiresAt != nil {
				exp = l.ExpiresAt.Local().Format("Mon Jan 2 15:04")
			}
			state, lvl := l.State(p.now())
			lines = append(lines, fields("login", l.Email, "plan", orDash(l.Plan()), "expires", exp)+"  "+levelStyle(lvl).Render(state))
		}
	}
	if len(r.aliases) > 0 {
		var parts []string
		for _, a := range r.aliases {
			s := a.Name + "claude"
			var extra []string
			if a.Model != "" {
				extra = append(extra, p.cfg.modelLabel(a.Model))
			}
			if len(a.Args) > 0 {
				extra = append(extra, strings.Join(a.Args, " "))
			}
			if len(extra) > 0 {
				s += dim.Render(" (" + strings.Join(extra, "; ") + ")")
			}
			parts = append(parts, s)
		}
		lines = append(lines, label.Render("aliases ")+strings.Join(parts, dim.Render(", ")))
	}
	lines = append(lines, fields("dir", r.profile.Account.ConfigDir(p.home)))
	for i := range lines {
		lines[i] = truncateWidth(lines[i], max(p.width-8, 20))
	}
	return box.Render(strings.Join(lines, "\n"))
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
			prof.Safe = res.safe
			return start(prof, args, home, log)
		case "login", "logout":
			if err := authCmd(cfg, home, res.action, []string{res.name}); err != nil {
				fmt.Fprintln(log, "claude-switcher:", err)
			}
		case "edit":
			if err := editProfile(cfg, path, home, []string{res.name}, log); err != nil {
				fmt.Fprintln(log, "claude-switcher:", err)
			}
		}
	}
}
