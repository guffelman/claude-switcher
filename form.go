package main

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	stepAccount = iota
	stepBackend
	stepModel
	stepMux
	stepSafe
	stepConfirm
)

type modelsMsg struct {
	backend string
	models  []string
	err     error
}

// aliasModel walks through an alias's fields one chooser at a time.
type aliasModel struct {
	cfg     *Config
	alias   Alias
	isNew   bool
	step    int
	ch      chooser
	logins  map[string]Login
	loading string
	note    string
	saved   bool
	width   int
	first   tea.Cmd
}

// aliasForm asks for an alias's account, backend, model and multiplexer. It
// reports false when the person backs out.
func aliasForm(cfg *Config, a Alias, isNew bool) (Alias, bool, error) {
	m := &aliasModel{cfg: cfg, alias: a, isNew: isNew, logins: loadLogins(loginsPath())}
	m.first = m.enter(stepAccount)
	if _, err := tea.NewProgram(m, tea.WithOutput(os.Stderr)).Run(); err != nil {
		return a, false, err
	}
	return m.alias, m.saved, nil
}

func (m *aliasModel) Init() tea.Cmd { return m.first }

func (m *aliasModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	return m, m.update(msg)
}

func (m *aliasModel) enter(step int) tea.Cmd {
	m.step, m.note, m.loading = step, "", ""
	switch step {
	case stepAccount:
		opts := []option{{value: "", label: "(none)", note: "no Claude login: for openclaude and other non-Claude backends", dim: true}}
		for _, a := range m.cfg.Accounts {
			state, _ := m.logins[a.Name].State(time.Now())
			if _, ok := m.logins[a.Name]; !ok {
				state = ""
			}
			opts = append(opts, option{value: a.Name, label: a.Name, note: strings.TrimSpace(a.Label + "  " + state)})
		}
		cur := m.alias.Account
		if m.isNew && cur == "" && len(m.cfg.Accounts) > 0 {
			cur = m.cfg.Accounts[0].Name
		}
		m.ch = newChooser("Account for "+m.alias.Name, opts, cur, false)
	case stepBackend:
		var opts []option
		for _, b := range m.cfg.AllBackends() {
			note := cmp.Or(b.Command, "claude")
			if b.BaseURL != "" {
				note += " → " + b.BaseURL
			}
			if _, err := exec.LookPath(cmp.Or(b.Command, "claude")); err != nil {
				note += "  (not installed)"
			}
			opts = append(opts, option{value: b.Name, label: b.Name, note: note})
		}
		m.ch = newChooser("Backend", opts, cmp.Or(m.alias.Backend, defaultBackend), false)
	case stepModel:
		b, _ := m.cfg.Backend(m.alias.Backend)
		if b.BaseURL != "" {
			m.loading = "asking " + b.Name + " which models it serves..."
			return func() tea.Msg { return fetchModels(b) }
		}
		m.setModels(b, nil, nil)
	case stepMux:
		def := cmp.Or(m.cfg.Mux, "none")
		opts := []option{{value: "", label: "(default)", note: "follows the config's mux, now " + def}}
		for _, x := range muxes {
			note := ""
			if x != "none" {
				if _, err := exec.LookPath(x); err != nil {
					note = "not installed; falls back to none"
				}
			} else {
				note = "run Claude directly in this terminal"
			}
			opts = append(opts, option{value: x, label: x, note: note, dim: note != "" && x != "none"})
		}
		m.ch = newChooser("Multiplexer", opts, m.alias.Mux, false)
	case stepSafe:
		cur := "skip"
		if m.alias.Safe {
			cur = "safe"
		}
		m.ch = newChooser("Permission prompts", []option{
			{value: "skip", label: "skip prompts", note: "the backend's default: Claude acts without asking"},
			{value: "safe", label: "safe", note: "Claude asks before edits and commands"},
		}, cur, false)
	}
	return nil
}

func (m *aliasModel) promptsText() string {
	switch {
	case !m.skipsPrompts():
		return "asks"
	case m.alias.Safe:
		return good.Render("safe")
	}
	return working.Render("skipped")
}

func (m *aliasModel) skipsPrompts() bool {
	b, _ := m.cfg.Backend(m.alias.Backend)
	return b.SkipPermissions
}

func fetchModels(b Backend) tea.Msg {
	models, err := listModels(b, os.Getenv)
	if err != nil && len(b.Start) > 0 {
		if runStart(b.Start) == nil {
			for deadline := time.Now().Add(30 * time.Second); err != nil && time.Now().Before(deadline); {
				time.Sleep(500 * time.Millisecond)
				models, err = listModels(b, os.Getenv)
			}
		}
	}
	return modelsMsg{b.Name, models, err}
}

func (m *aliasModel) setModels(b Backend, models []string, err error) {
	m.loading = ""
	var opts []option
	switch {
	case b.BaseURL != "" && err != nil:
		m.note = fmt.Sprintf("%s is not answering (%v); type a model id", b.Name, err)
	case b.BaseURL != "":
		for _, id := range models {
			opts = append(opts, option{value: id, label: id})
		}
	case cmp.Or(b.Command, "claude") == "claude":
		opts = []option{{value: "", label: "(default)", note: "Claude Code's own choice"}}
		for _, id := range []string{"opus", "sonnet", "haiku", "opus[1m]", "sonnet[1m]"} {
			opts = append(opts, option{value: id, label: id})
		}
	default:
		opts = []option{{value: "", label: "(default)", note: "the program's own setting"}}
	}
	m.ch = newChooser("Model", opts, m.alias.Model, true)
}

func (m *aliasModel) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
	case modelsMsg:
		b, _ := m.cfg.Backend(m.alias.Backend)
		if m.step == stepModel && m.loading != "" && msg.backend == b.Name {
			m.setModels(b, msg.models, msg.err)
		}
	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c":
			return tea.Quit
		case "esc", "shift+tab":
			if m.step == stepAccount {
				return tea.Quit
			}
			back := m.step - 1
			if back == stepSafe && !m.skipsPrompts() {
				back = stepMux
			}
			return m.enter(back)
		}
		if m.step == stepConfirm {
			if msg.String() == "enter" {
				m.saved = true
				return tea.Quit
			}
			return nil
		}
		if m.loading != "" {
			return nil
		}
		v, ok := m.ch.update(msg)
		if !ok {
			return nil
		}
		switch m.step {
		case stepAccount:
			m.alias.Account = v
		case stepBackend:
			if v != m.alias.Backend {
				m.alias.Model = ""
			}
			m.alias.Backend = v
			if v == defaultBackend {
				m.alias.Backend = ""
			}
		case stepModel:
			m.alias.Model = v
		case stepMux:
			m.alias.Mux = v
			if !m.skipsPrompts() {
				m.alias.Safe = false
				m.step = stepConfirm
				return nil
			}
		case stepSafe:
			m.alias.Safe = v == "safe"
			m.step = stepConfirm
			return nil
		}
		return m.enter(m.step + 1)
	}
	return nil
}

func (m *aliasModel) View() string {
	if m.saved {
		return ""
	}
	verb := "Edit"
	if m.isNew {
		verb = "New"
	}
	var b strings.Builder
	b.WriteString(titleBar.Render(" "+verb+" alias "+m.alias.Name+" ") + "  " + dim.Render(orDash(describe(m.alias))) + "\n\n")
	switch {
	case m.step == stepConfirm:
		b.WriteString(fields(
			"account", orDash(m.alias.Account),
			"backend", cmp.Or(m.alias.Backend, defaultBackend),
			"model", cmp.Or(m.alias.Model, "(default)"),
			"mux", cmp.Or(m.alias.Mux, "(default)"),
			"prompts", m.promptsText(),
			"command", m.alias.Name+"claude",
		) + "\n\n" + keyHints(200, "enter", "save", "esc", "back", "ctrl+c", "cancel") + "\n")
	case m.loading != "":
		b.WriteString(working.Render(m.loading) + "\n")
	default:
		if m.note != "" {
			b.WriteString(working.Render(m.note) + "\n")
		}
		b.WriteString(m.ch.view(12))
		b.WriteString("\n" + keyHints(200, "enter", "choose", "↑↓", "move", "esc", "back", "ctrl+c", "cancel") + "\n")
	}
	return b.String()
}
