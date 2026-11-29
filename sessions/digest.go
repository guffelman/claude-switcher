package sessions

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Turn is one readable step of a conversation: a prompt, a reply or a tool call.
type Turn struct {
	Role string    `json:"role"`
	Text string    `json:"text"`
	Time time.Time `json:"time,omitempty"`
}

// ReadTurns reads the main thread of a transcript. Thinking, tool results
// and subagent traffic are dropped; tool calls become one-line notes.
func ReadTurns(path string) ([]Turn, error) {
	var turns []Turn
	err := eachLine(path, func(l line) {
		switch l.Type {
		case "user":
			if p := prompt(l); p != "" && !repeated(turns, p) {
				turns = append(turns, Turn{Role: "user", Text: p, Time: l.Timestamp})
			}
		case "assistant":
			if l.IsSidechain {
				return
			}
			var m message
			if json.Unmarshal(l.Message, &m) != nil {
				return
			}
			for _, b := range blocks(m.Content) {
				switch b.Type {
				case "text":
					if t := strings.TrimSpace(b.Text); t != "" {
						turns = append(turns, Turn{Role: "assistant", Text: t, Time: l.Timestamp})
					}
				case "tool_use":
					turns = append(turns, Turn{Role: "tool", Text: toolNote(b), Time: l.Timestamp})
				}
			}
		}
	})
	return turns, err
}

// repeated reports a prompt that Claude Code logged twice in a row, as it
// does for a queued message.
func repeated(turns []Turn, p string) bool {
	return len(turns) > 0 && turns[len(turns)-1].Role == "user" && turns[len(turns)-1].Text == p
}

var toolKeys = []string{"command", "file_path", "path", "pattern", "url", "query", "description", "prompt", "skill"}

func toolNote(b block) string {
	var in map[string]any
	json.Unmarshal(b.Input, &in)
	for _, k := range toolKeys {
		if v, ok := in[k].(string); ok && v != "" {
			return fmt.Sprintf("[%s %s]", b.Name, clip(v, toolChars))
		}
	}
	return "[" + b.Name + "]"
}

const (
	toolChars = 160
	userChars = 2000
)

var labels = map[string]string{"user": "User: ", "assistant": "Claude: ", "tool": ""}

// replyFloor is how short replies get before tool notes start to go.
const replyFloor = 200

type limits struct{ user, reply, tool int }

// Condense renders turns as a plain transcript of at most budget bytes:
// "User: " and "Claude: " start a turn, "[" a tool call, and two spaces
// continue the turn above.
// When the whole thing is too long it cuts, in order: assistant replies
// down to replyFloor, tool notes (dropping them at the end), replies the
// rest of the way, then prompts. Turns are cut, not dropped from the end,
// so the latest work survives in even the longest sessions.
func Condense(turns []Turn, budget int) string {
	l := limits{user: userChars, reply: -1, tool: toolChars + 4}
	if full := render(turns, l); len(full) <= budget {
		return full
	}
	steps := []struct {
		lo, hi int
		set    func(*limits, int)
	}{
		{replyFloor, longestReply(turns), func(l *limits, n int) { l.reply = n }},
		{0, toolChars + 4, func(l *limits, n int) { l.tool = n }},
		{0, replyFloor, func(l *limits, n int) { l.reply = n }},
		{0, userChars, func(l *limits, n int) { l.user = n }},
	}
	for _, st := range steps {
		st.set(&l, st.lo)
		fits := func(n int) bool {
			try := l
			st.set(&try, n)
			return len(render(turns, try)) <= budget
		}
		if !fits(st.lo) {
			continue
		}
		n := st.lo + sort.Search(st.hi-st.lo+1, func(i int) bool { return !fits(st.lo + i) }) - 1
		st.set(&l, n)
		return render(turns, l)
	}
	return truncate(render(turns, l), budget)
}

func longestReply(turns []Turn) int {
	n := replyFloor
	for _, t := range turns {
		if t.Role == "assistant" {
			n = max(n, len(t.Text))
		}
	}
	return n
}

func render(turns []Turn, l limits) string {
	var b strings.Builder
	for _, t := range turns {
		text := t.Text
		switch t.Role {
		case "user":
			text = cut(text, l.user)
		case "assistant":
			if l.reply >= 0 {
				text = cut(text, l.reply)
			}
		case "tool":
			text = cut(text, l.tool)
		}
		if text == "" {
			continue
		}
		b.WriteString(labels[t.Role])
		b.WriteString(strings.ReplaceAll(strings.TrimSpace(Printable(text)), "\n", "\n  "))
		b.WriteByte('\n')
	}
	return b.String()
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n <= 0 {
		return ""
	}
	return strings.ToValidUTF8(s[:n], "") + " …"
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[len(s)-n:], "")
}
