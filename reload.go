package main

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/guffelman/claude-switcher/sessions"
)

const (
	reloadUsage     = "usage: reload [<session id>|--all] [--no-wait|--force] [--message <text>]"
	reloadExitWait  = 15 * time.Second
	reloadStartWait = 60 * time.Second
	reloadPoll      = 500 * time.Millisecond
	terminalWait    = 3 * time.Second
	openedHook      = "client-attached[77]"
	deadPane        = "remain-on-exit"
	effortTail      = 32 << 20
)

var efforts = strings.Fields("low medium high xhigh max")

var resumeWithoutAsking = []string{"CLAUDE_CODE_RESUME_THRESHOLD_MINUTES=1000000000", "CLAUDE_CODE_RESUME_TOKEN_THRESHOLD=1000000000"}

var (
	oneValueFlags   = strings.Fields("--agent --agents --append-system-prompt --append-system-prompt-file --autocompact --debug-file --effort --fallback-model --model -n --name --permission-mode --plugin-dir --plugin-url --remote-control-session-name-prefix --setting-sources --settings --system-prompt --system-prompt-file --system-prompt-snapshot")
	manyValueFlags  = strings.Fields("--add-dir --allowedTools --allowed-tools --betas --disallowedTools --disallowed-tools --mcp-config --tools")
	maybeValueFlags = strings.Fields("-d --debug --prompt-suggestions --remote-control")
	noValueFlags    = strings.Fields("--allow-dangerously-skip-permissions --ax-screen-reader --bare --brief --chrome --dangerously-skip-permissions --disable-slash-commands --exclude-dynamic-system-prompt-sections --ide --no-chrome --restricted --safe-mode --strict-mcp-config --verbose")
	startFlags      = strings.Fields("-r --resume -c --continue --fork-session --session-id --from-pr --teleport -w --worktree --tmux")
	startNoValue    = strings.Fields("-c --continue --fork-session --tmux")
)

func reloadArgs(old []string, id, mode, effort string) ([]string, error) {
	var kept []string
	canBypass := false
	for i := 0; i < len(old); {
		arg := old[i]
		i++
		if arg == "--" {
			break
		}
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		name, _, joined := strings.Cut(arg, "=")
		most := 0
		switch {
		case joined || slices.Contains(noValueFlags, name) || slices.Contains(startNoValue, name):
		case slices.Contains(manyValueFlags, name):
			most = len(old)
		case slices.Contains(oneValueFlags, name), slices.Contains(maybeValueFlags, name), slices.Contains(startFlags, name):
			most = 1
		case i < len(old) && !strings.HasPrefix(old[i], "-"):
			return nil, fmt.Errorf("it was started with %s, which reload does not know how to carry over", name)
		}
		from := i
		for i < len(old) && i-from < most && (slices.Contains(oneValueFlags, name) || !strings.HasPrefix(old[i], "-")) {
			i++
		}
		if strings.HasSuffix(name, "dangerously-skip-permissions") || name == "--permission-mode" && strings.HasSuffix(strings.Join(old[from-1:i], "="), "=bypassPermissions") {
			canBypass = true
		}
		if name == "--dangerously-skip-permissions" && mode != "" && mode != "bypassPermissions" {
			arg = "--allow-dangerously-skip-permissions"
		}
		if slices.Contains(startFlags, name) || mode != "" && name == "--permission-mode" || effort != "" && name == "--effort" {
			continue
		}
		kept = append(append(kept, arg), old[from:i]...)
	}
	if mode != "" && (mode != "bypassPermissions" || canBypass) {
		kept = append(kept, "--permission-mode", mode)
	}
	if effort != "" {
		kept = append(kept, "--effort", effort)
	}
	if id != "" {
		kept = append(kept, "--resume", id)
	}
	return kept, nil
}

var (
	styleCode = regexp.MustCompile("\x1b\\[([0-9;:]*)m")
	otherCode = regexp.MustCompile("\x1b(?:\\][^\x07\x1b]*(?:\x07|\x1b\\\\)|\\[[0-9;:?]*[A-Za-ln-z]|[()][A-Z0-9])")
)

var footerModes = []struct{ text, mode string }{
	{"⏵⏵ auto mode on", "auto"},
	{"⏸ plan mode on", "plan"},
	{"⏵⏵ accept edits on", "acceptEdits"},
	{"⏵⏵ bypass permissions on", "bypassPermissions"},
	{"⏵⏵ don't ask on", "dontAsk"},
	{"⏸ manual mode on", "manual"},
}

type reloadOptions struct {
	wait, force bool
	message     string
}

func withMessage(args []string, id, message string) []string {
	if id == "" || message == "" {
		return args
	}
	return append(slices.Clone(args), "--", message)
}

type promptBox struct {
	found, draft bool
	mode         string
}

func readPromptBox(screen string) promptBox {
	lines := strings.Split(strings.TrimRight(otherCode.ReplaceAllString(screen, ""), "\n"), "\n")
	rule := func(l string) bool {
		return strings.HasPrefix(strings.TrimSpace(styleCode.ReplaceAllString(l, "")), "──────")
	}
	bottom := len(lines) - 1
	for bottom >= 0 && !rule(lines[bottom]) {
		bottom--
	}
	top := bottom - 1
	for top >= 0 && !rule(lines[top]) {
		top--
	}
	if top < 0 || bottom-top < 2 || !strings.HasPrefix(strings.TrimSpace(styleCode.ReplaceAllString(lines[top+1], "")), "❯") {
		return promptBox{}
	}
	box := promptBox{found: true}
	typed := strings.TrimSpace(solidText(strings.Join(lines[top+1:bottom], "\n")))
	box.draft = strings.TrimSpace(strings.TrimPrefix(typed, "❯")) != ""
	box.mode = footerMode(lines[bottom+1:])
	return box
}

func footerMode(lines []string) string {
	mode := ""
	for _, l := range lines {
		l = strings.TrimSpace(styleCode.ReplaceAllString(l, ""))
		for _, m := range footerModes {
			if !strings.HasPrefix(l, m.text) {
				continue
			}
			if mode != "" && mode != m.mode {
				return ""
			}
			mode = m.mode
		}
	}
	return mode
}

func solidText(s string) string {
	var out strings.Builder
	faint, at := false, 0
	add := func(text string) {
		if !faint {
			out.WriteString(text)
		}
	}
	for _, m := range styleCode.FindAllStringSubmatchIndex(s, -1) {
		add(s[at:m[0]])
		at = m[1]
		codes := strings.Split(s[m[2]:m[3]], ";")
		for i := 0; i < len(codes); i++ {
			switch codes[i] {
			case "38", "48", "58":
				if i+1 < len(codes) && codes[i+1] == "2" {
					i += 4
				} else {
					i += 2
				}
			case "", "0", "22":
				faint = false
			case "2":
				faint = true
			}
		}
	}
	add(s[at:])
	return out.String()
}

type reloadTarget struct {
	id, config, name, pane string
	live                   sessions.Live
}

func (t reloadTarget) label() string {
	return cmp.Or(t.live.Name, t.name) + " (" + t.id[:min(8, len(t.id))] + ")"
}

func tmuxRun(args ...string) (string, error) {
	out, err := exec.Command("tmux", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("tmux %s: %s", args[0], cmp.Or(strings.TrimSpace(string(out)), err.Error()))
	}
	return strings.TrimRight(string(out), "\n"), nil
}

func reloadTargets(dirs []string) ([]reloadTarget, error) {
	out, err := tmuxRun("list-panes", "-a", "-F", "#{pane_pid} #{pane_id} #{session_name}")
	if err != nil {
		return nil, err
	}
	type pane struct{ id, session string }
	panes := map[int]pane{}
	for _, line := range strings.Split(out, "\n") {
		if f := strings.SplitN(line, " ", 3); len(f) == 3 {
			if pid, err := strconv.Atoi(f[0]); err == nil {
				panes[pid] = pane{f[1], f[2]}
			}
		}
	}
	var found []reloadTarget
	for _, dir := range dirs {
		for _, live := range sessions.LiveProcesses([]string{dir}) {
			if p, ok := panes[live.PID]; ok {
				found = append(found, reloadTarget{id: live.SessionID, config: dir, name: p.session, pane: p.id, live: live.Live})
			}
		}
	}
	slices.SortFunc(found, func(a, b reloadTarget) int { return strings.Compare(a.name, b.name) })
	return slices.CompactFunc(found, func(a, b reloadTarget) bool { return a.live.PID == b.live.PID }), nil
}

func pickTargets(found []reloadTarget, ref string, all bool) ([]reloadTarget, error) {
	var picked []reloadTarget
	for _, t := range found {
		if all && strings.HasPrefix(t.name, "claude-") || !all && (strings.HasPrefix(t.id, ref) || t.name == ref) {
			picked = append(picked, t)
		}
	}
	switch {
	case len(picked) == 0 && all:
		return nil, errors.New("no Claude sessions started by claude-switcher are running in tmux")
	case len(picked) == 0:
		return nil, fmt.Errorf("no Claude session %q is running in its own tmux pane", ref)
	case len(picked) > 1 && !all:
		return nil, fmt.Errorf("%q matches %d sessions; use more of the id", ref, len(picked))
	}
	return picked, nil
}

func (t reloadTarget) current() (reloadTarget, bool) {
	for _, live := range sessions.LiveProcesses([]string{t.config}) {
		if live.PID == t.live.PID {
			t.id, t.live = live.SessionID, live.Live
			return t, true
		}
	}
	return t, false
}

func (t reloadTarget) sharedWith() string {
	for _, live := range sessions.LiveProcesses([]string{t.config}) {
		if live.SessionID == t.id && live.PID != t.live.PID {
			return cmp.Or(live.Tmux, "process "+strconv.Itoa(live.PID))
		}
	}
	return ""
}

func (t reloadTarget) opened() bool {
	out, err := tmuxRun("list-clients", "-t", "="+t.name, "-F", "#{client_name}")
	return err == nil && out != ""
}

func (t reloadTarget) terminalKnown() bool {
	out, err := tmuxRun("list-clients", "-t", "="+t.name, "-F", "#{client_termtype}")
	return err == nil && strings.TrimSpace(out) != ""
}

func (t reloadTarget) reloadWhenOpened(message string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	command := tmuxShellWord(exe) + " reload " + tmuxShellWord(t.name)
	if message != "" {
		command += " " + tmuxShellWord("--message="+message)
	}
	command += " >/dev/null 2>&1"
	if config := os.Getenv("CLAUDE_SWITCHER_CONFIG"); config != "" {
		command = "CLAUDE_SWITCHER_CONFIG=" + tmuxShellWord(config) + " " + command
	}
	_, err = tmuxRun("set-hook", "-t", "="+t.name+":", openedHook, "run-shell -b "+tmuxQuoted(command))
	return err
}

func (t reloadTarget) blocked(force bool) (string, promptBox) {
	if why := busy(t.live.Status); why != "" && !force {
		return why, promptBox{}
	}
	screen, err := tmuxRun("capture-pane", "-e", "-p", "-t", t.pane)
	if err != nil {
		return err.Error(), promptBox{}
	}
	box := readPromptBox(screen)
	return box.blocked(force), box
}

func busy(status string) string {
	switch status {
	case "idle":
		return ""
	case "shell":
		return "a background command is running"
	}
	return "Claude is working"
}

func (b promptBox) blocked(force bool) string {
	switch {
	case !b.found:
		return "a question or menu is open"
	case b.draft && !force:
		return "it holds an unsent message"
	case b.mode == "":
		return "its permission mode cannot be read from the screen"
	}
	return ""
}

func hasTranscript(config, id string) (bool, error) {
	files, err := filepath.Glob(filepath.Join(config, "projects", "*", id+".jsonl"))
	if err != nil {
		return false, err
	}
	for _, f := range files {
		if found, err := hasPrompt(f); found || err != nil {
			return found, err
		}
	}
	return false, nil
}

func lastEffort(config, id string) (string, error) {
	if id == "" {
		return "", nil
	}
	files, err := filepath.Glob(filepath.Join(config, "projects", "*", id+".jsonl"))
	if err != nil {
		return "", err
	}
	for _, f := range files {
		b, err := readTail(f, effortTail)
		if err != nil {
			return "", err
		}
		lines := bytes.Split(b, []byte("\n"))
		for i := len(lines) - 1; i >= 0; i-- {
			var l struct {
				Type, Effort string
				IsSidechain  bool
			}
			if json.Unmarshal(lines[i], &l) == nil && l.Type == "assistant" && !l.IsSidechain && slices.Contains(efforts, l.Effort) {
				return l.Effort, nil
			}
		}
	}
	return "", nil
}

func readTail(path string, size int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	return io.ReadAll(io.NewSectionReader(f, max(0, info.Size()-size), size))
}

func hasPrompt(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	lines := bufio.NewReaderSize(f, 1<<20)
	for {
		b, err := lines.ReadBytes('\n')
		var l struct{ Type string }
		if json.Unmarshal(b, &l) == nil && l.Type == "user" {
			return true, nil
		}
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
}

func (t reloadTarget) reload(box promptBox, message string) error {
	args, env, err := processLaunch(t.live.PID)
	if err != nil {
		return err
	}
	id := t.id
	if found, err := hasTranscript(t.config, id); err != nil {
		return err
	} else if !found {
		id = ""
	}
	effort, err := lastEffort(t.config, id)
	if err != nil {
		return err
	}
	next, err := reloadArgs(args[1:], id, box.mode, effort)
	if err != nil {
		return err
	}
	path := args[0]
	if !filepath.IsAbs(path) {
		if path, err = exec.LookPath(path); err != nil {
			return err
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cwd, err := tmuxRun("display-message", "-p", "-t", t.pane, "#{pane_current_path}")
	if err != nil {
		return err
	}
	file, err := writeTemp(strings.Join(append(env, resumeWithoutAsking...), "\x00"))
	if err != nil {
		return err
	}
	respawn := []string{"respawn-pane", "-t", t.pane, "-c", strings.ReplaceAll(cwd, "#", "##"), tmuxLiteral(exe), "pane-exec", file, tmuxLiteral(path)}
	for _, a := range withMessage(next, id, message) {
		respawn = append(respawn, tmuxLiteral(a))
	}
	if strings.HasPrefix(t.name, "claude-") {
		if err := hideTmux(t.name); err != nil {
			os.Remove(file)
			return err
		}
	}
	if _, err := tmuxRun("set-option", "-p", "-t", t.pane, deadPane, "on"); err != nil {
		os.Remove(file)
		return err
	}
	keepPane := false
	defer func() {
		if !keepPane {
			tmuxRun("set-option", "-p", "-u", "-t", t.pane, deadPane)
		}
	}()
	until(terminalWait, t.terminalKnown)
	if _, err := tmuxRun("set-hook", "-u", "-t", "="+t.name+":", openedHook); err != nil {
		os.Remove(file)
		return err
	}
	if err := terminate(t.live.PID); err != nil {
		os.Remove(file)
		return err
	}
	if !until(reloadExitWait, func() bool {
		dead, err := tmuxRun("display-message", "-p", "-t", t.pane, "#{pane_dead}")
		return err == nil && dead == "1"
	}) {
		os.Remove(file)
		return errors.New("Claude did not exit; it was left as it is")
	}
	if _, err := tmuxRun(respawn...); err != nil {
		os.Remove(file)
		keepPane = true
		return fmt.Errorf("%w; bring it back with claude --resume %s", err, t.id)
	}
	exited := false
	if !until(reloadStartWait, func() bool {
		now, err := tmuxRun("display-message", "-p", "-t", t.pane, "#{pane_dead} #{pane_pid}")
		if err != nil {
			return false
		}
		dead, pid, _ := strings.Cut(now, " ")
		if exited = dead == "1"; exited {
			return true
		}
		for now, live := range sessions.LiveSessions([]string{t.config}) {
			if strconv.Itoa(live.PID) == pid && (id == "" || now == id) {
				return true
			}
		}
		return false
	}) {
		return fmt.Errorf("the new Claude has not opened the conversation yet; look at tmux session %s", t.name)
	}
	if exited {
		keepPane = true
		return fmt.Errorf("the new Claude stopped at once; tmux session %s shows why, and claude --resume %s brings it back", t.name, t.id)
	}
	return nil
}

func until(limit time.Duration, done func() bool) bool {
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if done() {
			return true
		}
	}
	return done()
}

func reloadAll(targets []reloadTarget, opts reloadOptions, out io.Writer) error {
	said, failed := map[int]string{}, 0
	for len(targets) > 0 {
		var later []reloadTarget
		for _, t := range targets {
			now, alive := t.current()
			if !alive {
				fmt.Fprintf(out, "closed    %s\n", t.label())
				continue
			}
			if other := now.sharedWith(); other != "" {
				fmt.Fprintf(out, "skipped   %s: the same conversation is also open in %s; close one of them first\n", now.label(), other)
				continue
			}
			if !now.opened() {
				if err := now.reloadWhenOpened(opts.message); err != nil {
					failed++
					fmt.Fprintf(out, "failed    %s: %v\n", now.label(), err)
					continue
				}
				fmt.Fprintf(out, "later     %s: reloads when you next open it\n", now.label())
				continue
			}
			why, box := now.blocked(opts.force)
			if why != "" {
				if said[now.live.PID] != why {
					said[now.live.PID] = why
					word := "waiting  "
					if !opts.wait {
						word = "skipped  "
					}
					fmt.Fprintf(out, "%s %s: %s\n", word, now.label(), why)
				}
				later = append(later, now)
				continue
			}
			if err := now.reload(box, opts.message); err != nil {
				failed++
				fmt.Fprintf(out, "failed    %s: %v\n", now.label(), err)
				continue
			}
			fmt.Fprintf(out, "reloaded  %s\n", now.label())
		}
		if !opts.wait {
			break
		}
		if targets = later; len(targets) > 0 {
			time.Sleep(reloadPoll)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d did not reload", failed)
	}
	return nil
}

func reloadCmd(cfg *Config, home string, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("reload", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	all := fs.Bool("all", false, "")
	noWait := fs.Bool("no-wait", false, "")
	force := fs.Bool("force", false, "")
	message := fs.String("message", "", "")
	if err := fs.Parse(reorder(args, "--all", "--no-wait", "--force")); err != nil || fs.NArg() > 1 || *all && fs.NArg() > 0 || *force && *noWait {
		return errors.New(reloadUsage)
	}
	e, err := newEngine(cfg, home)
	if err != nil {
		return err
	}
	found, err := reloadTargets(e.configDirs())
	if err != nil {
		return err
	}
	self := reloadTarget{}
	if pane := os.Getenv("TMUX_PANE"); pane != "" && os.Getenv("CLAUDECODE") != "" {
		if i := slices.IndexFunc(found, func(t reloadTarget) bool { return t.pane == pane }); i >= 0 {
			self = found[i]
		}
	}
	ref := cmp.Or(fs.Arg(0), self.id)
	if ref == "" && !*all {
		return errors.New(reloadUsage + "; without an id, run it inside a Claude session")
	}
	targets, err := pickTargets(found, ref, *all)
	if err != nil {
		return err
	}
	if *force {
		isSelf := func(t reloadTarget) bool { return self.id != "" && t.pane == self.pane }
		withSelf := slices.ContainsFunc(targets, isSelf)
		failed := reloadAll(slices.DeleteFunc(targets, isSelf), reloadOptions{force: true, message: *message}, out)
		if withSelf {
			return errors.Join(failed, reloadBehind(self.id, *message, out))
		}
		return failed
	}
	if self.id == "" || *noWait || !slices.ContainsFunc(targets, func(t reloadTarget) bool { return t.pane == self.pane }) {
		return reloadAll(targets, reloadOptions{wait: !*noWait, message: *message}, out)
	}
	if *all {
		return reloadBehind("--all", *message, out)
	}
	return reloadBehind(self.id, *message, out)
}

func reloadBehind(what, message string, out io.Writer) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	path, err := startLog("reload")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	log, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(exe, "reload", what, "--message="+message)
	cmd.Stdout, cmd.Stderr = log, log
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "CLAUDECODE=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	fmt.Fprintf(out, "each session reloads by itself once Claude is idle and its prompt is empty (log: %s)\n", path)
	return cmd.Process.Release()
}
