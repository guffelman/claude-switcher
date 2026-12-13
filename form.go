package main

import (
	"cmp"
	"os"
	"os/exec"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	stepProfile = iota
	stepProvider
	stepModel
	stepMux
	stepConfirm
)

// draft is what a form edits: an alias (profile and model) or a profile (provider, model, mux).
type draft struct {
	name, kind                    string
	isNew                         bool
	profile, provider, model, mux string
}

type modelsMsg struct {
	provider string
	models   []string
	err      error
}

type formModel struct {
	cfg     *Config
	d       draft
	steps   []int
	at      int
	ch      chooser
	loading string
	note    string
	saved   bool
	first   tea.Cmd
}

// runForm walks through the draft's fields one chooser at a time. It reports
// false when the person backs out.
func runForm(cfg *Config, d draft) (draft, bool, error) {
	m := newForm(cfg, d)
	if _, err := tea.NewProgram(m, tea.WithOutput(os.Stderr)).Run(); err != nil {
		return d, false, err
	}
	return m.d, m.saved, nil
}

func newForm(cfg *Config, d draft) *formModel {
	m := &formModel{cfg: cfg, d: d}
	m.steps = []int{stepProvider, stepModel, stepMux, stepConfirm}
	if d.kind == "alias" {
		m.steps = []int{stepProfile, stepModel, stepConfirm}
	}
	m.first = m.enter(0)
	return m
}

func (m *formModel) step() int { return m.steps[m.at] }

// provider is the one the model is chosen from: the alias's profile's, or the profile's own.
func (m *formModel) provider() Provider {
	name := m.d.provider
	if m.d.kind == "alias" {
		if a := m.cfg.account(m.d.profile); a != nil {
			name = a.Provider
		}
	}
	b, _ := m.cfg.Provider(name)
	return b
}

func (m *formModel) enter(at int) tea.Cmd {
	m.at, m.note, m.loading = at, "", ""
	switch m.step() {
	case stepProfile:
		var opts []option
		for _, a := range m.cfg.Accounts {
			p, _ := m.cfg.Profile(a.Name)
			opts = append(opts, option{value: a.Name, label: a.Name, note: strings.TrimSpace(a.Label + "  " + p.Provider.Name)})
		}
		m.ch = newChooser("Profile for "+m.d.name, opts, m.d.profile, false)
	case stepProvider:
		var opts []option
		for _, b := range m.cfg.AllProviders() {
			note := cmp.Or(b.Command, "claude")
			if b.BaseURL != "" {
				note += " → " + b.BaseURL
			}
			if _, err := exec.LookPath(cmp.Or(b.Command, "claude")); err != nil {
				note += "  (not installed)"
			}
			opts = append(opts, option{value: b.Name, label: b.Name, note: note})
		}
		m.ch = newChooser("Provider", opts, cmp.Or(m.d.provider, defaultProvider), false)
	case stepModel:
		b := m.provider()
		if b.BaseURL != "" {
			m.loading = "asking " + b.Name + " which models it serves..."
			return func() tea.Msg { return fetchModels(b) }
		}
		m.setModels(b, nil, nil)
	case stepMux:
		opts := []option{{value: "", label: "(default)", note: "follows the config's mux, now " + cmp.Or(m.cfg.Mux, "none")}}
		for _, x := range muxes {
			note := "run Claude directly in this terminal"
			if x != "none" {
				note = ""
				if _, err := exec.LookPath(x); err != nil {
					note = "not installed; falls back to none"
				}
			}
			opts = append(opts, option{value: x, label: x, note: note, dim: note != "" && x != "none"})
		}
		m.ch = newChooser("Multiplexer", opts, m.d.mux, false)
	}
	return nil
}

func fetchModels(b Provider) tea.Msg {
	models, err := listModels(b, os.Getenv)
	if err != nil && len(b.Start) > 0 {
		if _, serr := runStart(b); serr == nil {
			for deadline := time.Now().Add(30 * time.Second); err != nil && time.Now().Before(deadline); {
				time.Sleep(500 * time.Millisecond)
				models, err = listModels(b, os.Getenv)
			}
		}
	}
	return modelsMsg{b.Name, models, err}
}

// inherited names the model used when this one is left empty.
func (m *formModel) inherited() string {
	if m.d.kind == "alias" {
		if a := m.cfg.account(m.d.profile); a != nil {
			p, _ := m.cfg.Profile(a.Name)
			return "the profile's: " + cmp.Or(shortModel(p.Model), "provider default")
		}
	}
	return "the provider's: " + cmp.Or(shortModel(m.provider().Model), "its own choice")
}

func (m *formModel) setModels(b Provider, models []string, err error) {
	m.loading = ""
	opts := []option{{value: "", label: "(default)", note: m.inherited()}}
	switch {
	case b.BaseURL != "" && err != nil:
		m.note = b.Name + " is not answering (" + err.Error() + "); type a model id"
	case b.BaseURL != "":
		for _, id := range models {
			note := ""
			if short := shortModel(id); short != id {
				note = id
			}
			opts = append(opts, option{value: id, label: shortModel(id), note: note})
		}
	case cmp.Or(b.Command, "claude") == "claude":
		for _, id := range []string{"opus", "sonnet", "haiku", "opus[1m]", "sonnet[1m]"} {
			opts = append(opts, option{value: id, label: id})
		}
	}
	m.ch = newChooser("Default model", opts, m.d.model, true)
}

func (m *formModel) Init() tea.Cmd { return m.first }

func (m *formModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	return m, m.update(msg)
}

func (m *formModel) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case modelsMsg:
		if m.step() == stepModel && m.loading != "" && msg.provider == m.provider().Name {
			m.setModels(m.provider(), msg.models, msg.err)
		}
	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c":
			return tea.Quit
		case "esc", "shift+tab":
			if m.at == 0 {
				return tea.Quit
			}
			return m.enter(m.at - 1)
		}
		if m.step() == stepConfirm {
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
		switch m.step() {
		case stepProfile:
			if v != m.d.profile {
				m.d.model = ""
			}
			m.d.profile = v
		case stepProvider:
			if v == defaultProvider {
				v = ""
			}
			if v != m.d.provider {
				m.d.model = ""
			}
			m.d.provider = v
		case stepModel:
			m.d.model = v
		case stepMux:
			m.d.mux = v
		}
		return m.enter(m.at + 1)
	}
	return nil
}

func (m *formModel) View() string {
	if m.saved {
		return ""
	}
	verb := "Edit"
	if m.d.isNew {
		verb = "New"
	}
	var b strings.Builder
	b.WriteString(titleBar.Render(" "+verb+" "+m.d.kind+" "+m.d.name+" ") + "\n\n")
	switch {
	case m.step() == stepConfirm:
		model := cmp.Or(m.d.model, "(default) "+m.inherited())
		if m.d.kind == "alias" {
			b.WriteString(fields("profile", m.d.profile, "model", model, "command", m.d.name+"claude"))
		} else {
			b.WriteString(fields("provider", cmp.Or(m.d.provider, defaultProvider), "model", model, "mux", cmp.Or(m.d.mux, "(default)")))
		}
		b.WriteString("\n\n" + keyHints(200, "enter", "save", "esc", "back", "ctrl+c", "cancel") + "\n")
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
