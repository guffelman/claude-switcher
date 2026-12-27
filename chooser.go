package main

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/lipgloss/table"
)

// option is one choice in a chooser. Value "" is a real choice (such as "default"), so labels are shown, not values.
type option struct {
	value, label, note string
	dim                bool
	// typed marks the row a paths chooser adds for the text in its filter.
	typed bool
}

// chooser is a filterable list. With custom set, typed text that matches no
// option can be chosen as it is.
type chooser struct {
	title  string
	opts   []option
	shown  []int
	cursor int
	filter textinput.Model
	custom bool
	// paths matches typed paths by prefix and always offers what was typed, so
	// a new folder is never mistaken for one that looks like it.
	paths bool
}

func newChooser(title string, opts []option, current string, custom bool) chooser {
	ti := textinput.New()
	ti.Prompt = "› "
	ti.Placeholder = "type to filter"
	if custom {
		ti.Placeholder = "type to filter, or enter any value"
	}
	ti.Focus()
	c := chooser{title: title, opts: opts, filter: ti, custom: custom}
	c.refilter()
	if i := slices.IndexFunc(c.shown, func(i int) bool { return opts[i].value == current }); i >= 0 {
		c.cursor = i
	}
	return c
}

func (c *chooser) refilter() {
	q := strings.ToLower(strings.TrimSpace(c.filter.Value()))
	c.shown = c.shown[:0]
	type hit struct{ i, score int }
	if c.paths {
		c.opts = slices.DeleteFunc(c.opts, func(o option) bool { return o.typed })
	}
	typed := strings.TrimSpace(c.filter.Value())
	rooted := c.paths && (strings.HasPrefix(typed, "/") || strings.HasPrefix(typed, "~") || drivePath.MatchString(typed))
	var hits []hit
	for i, o := range c.opts {
		if q == "" {
			c.shown = append(c.shown, i)
			continue
		}
		if rooted {
			if strings.HasPrefix(strings.ToLower(o.label), q) {
				c.shown = append(c.shown, i)
			}
			continue
		}
		if s, _, ok := fuzzyMatch(q, strings.ToLower(o.label+" "+o.note)); ok {
			if strings.EqualFold(o.label, q) {
				s += 1000
			}
			hits = append(hits, hit{i, s})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return b.score - a.score })
	for _, h := range hits {
		c.shown = append(c.shown, h.i)
	}
	if c.paths && typed != "" {
		c.offerTyped(typed, rooted || strings.ContainsAny(typed, `/\`))
	}
	c.cursor = min(c.cursor, max(len(c.shown)-1, 0))
}

// offerTyped puts the row for the typed text first when it is a path, or is
// exactly a known one, and last when it may be a search.
func (c *chooser) offerTyped(typed string, isPath bool) {
	at := slices.IndexFunc(c.shown, func(i int) bool { return c.opts[i].label == typed })
	if at >= 0 {
		row := c.shown[at]
		c.shown = slices.Insert(slices.Delete(c.shown, at, at+1), 0, row)
		return
	}
	c.opts = append(c.opts, option{value: typed, label: typed, note: "as typed", typed: true})
	at = len(c.shown)
	if isPath {
		at = 0
	}
	c.shown = slices.Insert(c.shown, at, len(c.opts)-1)
}

// update handles a key and reports a choice when one is made.
func (c *chooser) update(k tea.KeyMsg) (value string, chosen bool) {
	switch k.String() {
	case "up", "ctrl+p":
		c.cursor = max(c.cursor-1, 0)
	case "down", "ctrl+n":
		c.cursor = min(c.cursor+1, max(len(c.shown)-1, 0))
	case "tab":
		if c.paths && len(c.shown) > 0 {
			c.filter.SetValue(c.opts[c.shown[c.cursor]].label)
			c.filter.CursorEnd()
			c.cursor = 0
			c.refilter()
		}
	case "enter":
		if len(c.shown) > 0 {
			return c.opts[c.shown[c.cursor]].value, true
		}
		if typed := strings.TrimSpace(c.filter.Value()); c.custom && typed != "" {
			return typed, true
		}
	default:
		before := c.filter.Value()
		c.filter, _ = c.filter.Update(k)
		if c.filter.Value() != before {
			c.cursor = 0
			c.refilter()
		}
	}
	return "", false
}

func (c *chooser) view(height int) string {
	var b strings.Builder
	b.WriteString(section.Render(c.title) + "\n" + c.filter.View() + "\n")
	first := max(0, c.cursor-height+1)
	for row, i := range c.shown {
		if row < first || row >= first+height {
			continue
		}
		o := c.opts[i]
		line := padRight(o.label, 28) + " " + o.note
		switch {
		case row == c.cursor:
			line = pick.Render(line)
		case o.dim:
			line = dim.Render(line)
		}
		b.WriteString("  " + line + "\n")
	}
	if len(c.shown) == 0 {
		if c.custom {
			b.WriteString(dim.Render("  enter uses what you typed") + "\n")
		} else {
			b.WriteString(dim.Render("  nothing matches") + "\n")
		}
	}
	return b.String()
}

var (
	titleBar  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("0")).Background(lipgloss.Color("12"))
	keyStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("12")).Bold(true)
	detailBox = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("8")).Padding(0, 1)
)

// printTable draws a bordered table in a terminal and aligned plain text anywhere else, so scripts can parse it.
func printTable(out io.Writer, headers []string, rows [][]string) error {
	if f, ok := out.(*os.File); ok && isTerminal(f) {
		t := table.New().Border(lipgloss.RoundedBorder()).BorderStyle(dim).Headers(headers...).Rows(rows...).
			StyleFunc(func(row, col int) lipgloss.Style {
				if row == table.HeaderRow {
					return section.Padding(0, 1)
				}
				return lipgloss.NewStyle().Padding(0, 1)
			})
		_, err := fmt.Fprintln(out, t.Render())
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, strings.Join(headers, "\t"))
	for _, r := range rows {
		fmt.Fprintln(tw, strings.Join(r, "\t"))
	}
	return tw.Flush()
}

func levelStyle(lvl int) lipgloss.Style {
	switch lvl {
	case levelGood:
		return good
	case levelWarn:
		return working
	}
	return bad
}
