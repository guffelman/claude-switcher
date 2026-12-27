package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/guffelman/claude-switcher/sessions"
	"github.com/guffelman/claude-switcher/summary"
)

// sessionEvent is one line of `sessions list --json`. It is the contract
// other clients (such as a phone app over ssh) read, so fields only grow.
type sessionEvent struct {
	Event   string            `json:"event"`
	Session *sessions.Session `json:"session,omitempty"`
	Key     string            `json:"key,omitempty"`
	Summary *summary.Summary  `json:"summary,omitempty"`
	Stale   bool              `json:"stale,omitempty"`
	Machine string            `json:"machine,omitempty"`
	Message string            `json:"message,omitempty"`
}

const (
	indexFile    = "index-5.json"
	digestBudget = 200000
	strayMaxAge  = 24 * time.Hour
	pressureWait = 30 * time.Second
	pipeWait     = 2 * time.Second
)

type engine struct {
	cfg      *Config
	home     string
	host     string
	cacheDir string
	cache    summary.Cache
	model    summary.Model
	workers  int
	// tmuxOf finds the tmux session a process runs in; nil means tmuxSession.
	tmuxOf func(pid int) (string, bool)
}

func newEngine(cfg *Config, home string) (*engine, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return nil, err
	}
	dir = filepath.Join(dir, "claude-switcher")
	return &engine{
		cfg:      cfg,
		home:     home,
		host:     hostName(),
		cacheDir: dir,
		cache:    summary.Cache{Dir: filepath.Join(dir, "summaries")},
		workers:  1,
	}, nil
}

func hostName() string {
	h, err := os.Hostname()
	if err != nil {
		return "local"
	}
	h, _, _ = strings.Cut(strings.ToLower(h), ".")
	return h
}

// accountDirs returns the configured accounts, or every ~/.claude* config
// dir when none are configured.
func (e *engine) accountDirs() []sessions.AccountDir {
	var out []sessions.AccountDir
	for _, a := range e.accounts() {
		out = append(out, sessions.AccountDir{Name: a.Name, Dir: a.ConfigDir(e.home)})
	}
	return out
}

func (e *engine) accounts() []Account {
	if len(e.cfg.Accounts) > 0 {
		return e.cfg.Accounts
	}
	dirs, _ := filepath.Glob(filepath.Join(e.home, ".claude*"))
	var out []Account
	for _, d := range dirs {
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
			continue
		}
		name := strings.TrimPrefix(filepath.Base(d), ".claude-")
		if d == standardDir(e.home) {
			name = "default"
		}
		if validName.MatchString(name) {
			out = append(out, Account{Name: name, Dir: d})
		}
	}
	return out
}

func (e *engine) stores() []sessions.Store {
	extra := slices.Clone(e.cfg.Sessions.Stores)
	for i, s := range extra {
		extra[i] = expandHome(s, e.home)
	}
	return sessions.Discover(e.accountDirs(), append(extra, e.strayStores()...))
}

type strayFile struct {
	Scanned time.Time `json:"scanned"`
	Dirs    []string  `json:"dirs"`
}

func (e *engine) strayStores() []string {
	var f strayFile
	b, _ := os.ReadFile(filepath.Join(e.cacheDir, "stores.json"))
	json.Unmarshal(b, &f)
	return slices.DeleteFunc(f.Dirs, e.ignored)
}

// ignored reports whether dir is one of the config's ignored dirs or inside one.
func (e *engine) ignored(dir string) bool {
	return slices.ContainsFunc(e.cfg.Sessions.Ignore, func(ig string) bool {
		ig = expandHome(ig, e.home)
		if real, err := filepath.EvalSymlinks(ig); err == nil {
			ig = real
		}
		rel, err := filepath.Rel(ig, dir)
		return err == nil && filepath.IsLocal(rel)
	})
}

func (e *engine) strayStale() bool {
	var f strayFile
	b, err := os.ReadFile(filepath.Join(e.cacheDir, "stores.json"))
	return err != nil || json.Unmarshal(b, &f) != nil || time.Since(f.Scanned) > strayMaxAge
}

// scanStrays walks the home dir for session stores outside the account dirs.
func (e *engine) scanStrays(ctx context.Context) error {
	dirs, err := sessions.FindStores(ctx, e.home)
	if err != nil {
		return err
	}
	f := strayFile{Scanned: time.Now(), Dirs: dirs}
	return writeJSON(filepath.Join(e.cacheDir, "stores.json"), f)
}

func (e *engine) listLocal() ([]sessions.Session, error) {
	indexPath := filepath.Join(e.cacheDir, indexFile)
	known := map[string]sessions.Session{}
	if b, err := os.ReadFile(indexPath); err == nil {
		json.Unmarshal(b, &known)
	}

	var all []sessions.Session
	var errs []error
	stores := e.stores()
	for _, st := range stores {
		list, err := sessions.ScanStore(st, known)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		all = append(all, list...)
	}

	processes := sessions.LiveProcesses(e.configDirs())
	live := map[string]sessions.Live{}
	for _, p := range processes {
		if p.Tmux == "" {
			p.Tmux, _ = e.findTmux(p.PID)
		}
		live[p.SessionID] = p.Live
	}
	listed := map[string]bool{}
	index := map[string]sessions.Session{}
	for i := range all {
		all[i].Machine = e.host
		all[i].Live = nil
		if l, ok := live[all[i].ID]; ok {
			all[i].Live = &l
		}
		index[all[i].Path] = all[i]
		listed[all[i].ID] = true
	}
	for _, s := range sessions.Unprompted(processes, listed, stores) {
		s.Machine = e.host
		if l, ok := live[s.ID]; ok {
			s.Live = &l
		}
		all = append(all, s)
	}
	if err := writeJSON(indexPath, index); err != nil {
		errs = append(errs, err)
	}
	sortRecent(all)
	return all, errors.Join(errs...)
}

// configDirs are the Claude config dirs whose sessions/ records say which
// sessions are open: every account's, and the dir around each stray store.
func (e *engine) configDirs() []string {
	var dirs []string
	for _, a := range e.accountDirs() {
		dirs = append(dirs, a.Dir)
	}
	for _, st := range e.stores() {
		dirs = append(dirs, filepath.Dir(st.Dir))
	}
	return dirs
}

// checkClosed refuses to change a session on this machine that a running
// claude has open, since it keeps appending to the transcript.
func (e *engine) checkClosed(s sessions.Session) error {
	if !e.isLocal(s) {
		if s.Live != nil {
			return fmt.Errorf("session %s is open in claude on %s (pid %d, %s); close it first", s.ID[:8], s.Machine, s.Live.PID, s.Live.Status)
		}
		return nil
	}
	dirs := append(e.configDirs(), filepath.Dir(s.Store))
	if l, ok := sessions.LiveSessions(dirs)[s.ID]; ok {
		return fmt.Errorf("session %s is open in claude (pid %d, %s); close it first", s.ID[:8], l.PID, l.Status)
	}
	return nil
}

func sortRecent(list []sessions.Session) {
	slices.SortStableFunc(list, func(a, b sessions.Session) int { return b.ModTime.Compare(a.ModTime) })
}

func (e *engine) machine(name string) (Machine, bool) {
	i := slices.IndexFunc(e.cfg.Sessions.Machines, func(m Machine) bool { return m.Name == name })
	if i < 0 {
		return Machine{}, false
	}
	return e.cfg.Sessions.Machines[i], true
}

func (e *engine) isLocal(s sessions.Session) bool { return s.Machine == e.host }

// liveTmux names the tmux session a session on this machine is running in.
func (e *engine) liveTmux(s sessions.Session) (string, bool) {
	if s.Live == nil || !e.isLocal(s) {
		return "", false
	}
	return e.findTmux(s.Live.PID)
}

func (e *engine) findTmux(pid int) (string, bool) {
	if e.tmuxOf != nil {
		return e.tmuxOf(pid)
	}
	return tmuxSession(pid)
}

func (e *engine) listRemote(ctx context.Context, m Machine) ([]sessions.Session, error) {
	out, err := remoteOutput(ctx, m, "sessions", "list", "--json", "--local", "--no-summary")
	if err != nil {
		return nil, err
	}
	var list []sessions.Session
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var ev sessionEvent
		if json.Unmarshal(sc.Bytes(), &ev) != nil || ev.Session == nil {
			continue
		}
		if !ev.Session.Plausible() {
			continue
		}
		ev.Session.Machine = m.Name
		ev.Session.Clean()
		list = append(list, *ev.Session)
	}
	return list, sc.Err()
}

// run lists every session and streams summaries as they finish. emit may be
// called from several goroutines at once; run serializes the calls.
func (e *engine) run(ctx context.Context, local, summarize bool, emit func(sessionEvent)) {
	var mu sync.Mutex
	send := func(ev sessionEvent) {
		mu.Lock()
		defer mu.Unlock()
		emit(ev)
	}

	queue := newWorkQueue()
	var workers sync.WaitGroup
	if summarize && e.model != nil {
		for range max(e.workers, 1) {
			workers.Go(func() { e.work(ctx, queue, send) })
		}
	}
	seen := map[string]bool{}
	var seenMu sync.Mutex
	publish := func(list []sessions.Session) {
		for _, s := range list {
			seenMu.Lock()
			dup := seen[s.Key()]
			seen[s.Key()] = true
			seenMu.Unlock()
			if dup {
				continue
			}
			send(sessionEvent{Event: "session", Session: &s, Key: s.Key()})
			if s.Size > 0 && e.sendCached(s, send) && summarize && e.model != nil {
				queue.push(s)
			}
		}
	}

	list, err := e.listLocal()
	if err != nil {
		send(sessionEvent{Event: "error", Machine: e.host, Message: err.Error()})
	}
	publish(list)

	var listing sync.WaitGroup
	if !local {
		for _, m := range e.cfg.Sessions.Machines {
			listing.Go(func() {
				list, err := e.listRemote(ctx, m)
				if err != nil {
					send(sessionEvent{Event: "error", Machine: m.Name, Message: err.Error()})
					return
				}
				publish(list)
			})
		}
	}
	if e.strayStale() {
		listing.Go(func() {
			if err := e.scanStrays(ctx); err != nil {
				if ctx.Err() == nil {
					send(sessionEvent{Event: "error", Machine: e.host, Message: err.Error()})
				}
				return
			}
			list, _ := e.listLocal()
			publish(list)
		})
	}
	listing.Wait()
	send(sessionEvent{Event: "listed"})
	queue.close()
	workers.Wait()
	send(sessionEvent{Event: "done"})
}

// sendCached emits a cached summary and reports whether the session still
// needs summarizing.
func (e *engine) sendCached(s sessions.Session, send func(sessionEvent)) bool {
	entry, ok := e.cache.Get(s.Machine, s.ID)
	if !ok {
		return true
	}
	fresh := entry.Fresh(s.Size, s.ModTime, time.Now())
	send(sessionEvent{Event: "summary", Key: s.Key(), Summary: &entry.Summary, Stale: !fresh})
	return !fresh || entry.Summary.Recent == ""
}

func (e *engine) work(ctx context.Context, queue *workQueue, send func(sessionEvent)) {
	for {
		s, ok := queue.pop()
		if !ok {
			return
		}
		if ctx.Err() != nil {
			continue
		}
		if err := e.waitForMemory(ctx, send); err != nil {
			continue
		}
		send(sessionEvent{Event: "working", Key: s.Key()})
		sum, err := e.summarize(ctx, s, false)
		if err != nil {
			if ctx.Err() == nil {
				send(sessionEvent{Event: "error", Key: s.Key(), Machine: s.Machine, Message: err.Error()})
			}
			continue
		}
		send(sessionEvent{Event: "summary", Key: s.Key(), Summary: &sum})
	}
}

// summarize writes a session's summary and its recent summary. A cached
// summary that is still fresh only gets its missing recent part, unless
// force is set.
func (e *engine) summarize(ctx context.Context, s sessions.Session, force bool) (summary.Summary, error) {
	text, err := e.digest(ctx, s)
	if err != nil {
		return summary.Summary{}, err
	}
	if strings.TrimSpace(text) == "" {
		return summary.Summary{Title: s.Name(), Status: "unknown", Text: "Empty session.", Recent: "Nothing happened yet.", Model: "none"}, nil
	}

	entry, ok := e.cache.Get(s.Machine, s.ID)
	sum := entry.Summary
	if force || !ok || !entry.Fresh(s.Size, s.ModTime, time.Now()) {
		if sum, err = summary.Summarize(ctx, e.model, text); err != nil {
			return summary.Summary{}, err
		}
		entry = summary.Entry{Size: s.Size, ModTime: s.ModTime, Created: time.Now()}
	}
	recent, err := summary.Recent(ctx, e.model, text)
	switch {
	case err != nil:
		sum.Recent = "No recent summary: " + err.Error()
	case recent == "":
		sum.Recent = "No recent summary: the model returned nothing."
	default:
		sum.Recent = recent
	}
	entry.Summary = sum
	return sum, e.cache.Put(s.Machine, s.ID, entry)
}

const transcriptBudget = 4 << 20

// transcript is the condensed conversation for reading, much longer than
// what the model is given.
func (e *engine) transcript(ctx context.Context, s sessions.Session) (string, error) {
	if !e.isLocal(s) {
		m, ok := e.machine(s.Machine)
		if !ok {
			return "", fmt.Errorf("no machine %q configured", s.Machine)
		}
		out, err := remoteOutput(ctx, m, "sessions", "digest", "--budget", strconv.Itoa(transcriptBudget), s.Path)
		return string(out), err
	}
	turns, err := readTurns(s.Path)
	if err != nil {
		return "", err
	}
	return sessions.Condense(turns, transcriptBudget), nil
}

// readTurns reads a transcript; an open session nothing was typed in has none yet.
func readTurns(path string) ([]sessions.Turn, error) {
	turns, err := sessions.ReadTurns(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return turns, err
}

func (e *engine) digest(ctx context.Context, s sessions.Session) (string, error) {
	if !e.isLocal(s) {
		m, ok := e.machine(s.Machine)
		if !ok {
			return "", fmt.Errorf("no machine %q configured", s.Machine)
		}
		out, err := remoteOutput(ctx, m, "sessions", "digest", s.Path)
		return string(out), err
	}
	turns, err := readTurns(s.Path)
	if err != nil {
		return "", err
	}
	return sessions.Condense(turns, digestBudget), nil
}

// waitForMemory holds local model work while macOS reports memory
// pressure above normal, so summarizing never competes with the workday.
func (e *engine) waitForMemory(ctx context.Context, send func(sessionEvent)) error {
	if !e.localModel() {
		return nil
	}
	paused := false
	for pressure() > 1 {
		if !paused {
			send(sessionEvent{Event: "status", Message: "memory pressure is above normal; summaries paused"})
			paused = true
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pressureWait):
		}
	}
	if paused {
		send(sessionEvent{Event: "status", Message: "memory pressure normal; summaries resumed"})
	}
	return nil
}

func (e *engine) localModel() bool {
	switch m := e.model.(type) {
	case *summary.Apple:
		return true
	case *summary.OpenAI:
		return strings.Contains(m.BaseURL, "localhost") || strings.Contains(m.BaseURL, "127.0.0.1")
	}
	return false
}

func pressure() int {
	if runtime.GOOS != "darwin" {
		return 1
	}
	out, err := exec.Command("sysctl", "-n", "kern.memorystatus_vm_pressure_level").Output()
	if err != nil {
		return 1
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return n
}

// newModel builds the summarizer from config, with an optional override
// such as "anthropic" or "openai".
func newModel(c ModelConfig, override string) (summary.Model, error) {
	provider := c.Provider
	if override != "" {
		provider = override
	}
	switch provider {
	case "", "apple":
		helper, err := summary.FindHelper()
		if err != nil {
			return nil, err
		}
		return &summary.Apple{Helper: helper}, nil
	case "openai":
		if c.BaseURL == "" || c.Model == "" {
			return nil, errors.New(`the openai provider needs "baseURL" and "model" under sessions.model in the config`)
		}
		key := ""
		if c.APIKeyEnv != "" {
			key = os.Getenv(c.APIKeyEnv)
		}
		if c.Chars != 0 && c.Chars < summary.MinWindow {
			return nil, fmt.Errorf(`sessions.model.chars must be at least %d`, summary.MinWindow)
		}
		return &summary.OpenAI{BaseURL: c.BaseURL, Model: c.Model, APIKey: key, Chars: c.Chars}, nil
	case "anthropic":
		return &summary.Anthropic{Model: c.Model}, nil
	}
	return nil, fmt.Errorf("unknown model provider %q; use apple, openai or anthropic", provider)
}

// remoteOutput runs claude-switcher on a machine over ssh. The arguments
// travel base64-encoded so the remote login shell (sh, fish, PowerShell)
// never has to parse them.
func remoteOutput(ctx context.Context, m Machine, args ...string) ([]byte, error) {
	cmd := remoteCommand(ctx, m, false, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	// A shared connection left in the background may hold stderr open.
	cmd.WaitDelay = pipeWait
	out, err := cmd.Output()
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			err = remoteError{msg, err}
		}
		return nil, fmt.Errorf("%s: %w", m.Name, err)
	}
	return out, nil
}

// remoteError reads as what the other side printed, and unwraps to how it exited.
type remoteError struct {
	msg string
	err error
}

func (e remoteError) Error() string { return e.msg }
func (e remoteError) Unwrap() error { return e.err }

// runRemote hands this terminal to a command on another machine.
func runRemote(ctx context.Context, m Machine, args []string) error {
	cmd := remoteCommand(ctx, m, true, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

func remoteCommand(ctx context.Context, m Machine, tty bool, args ...string) *exec.Cmd {
	b, _ := json.Marshal(args)
	sshArgs := append([]string{"-o", "ConnectTimeout=8"}, shareArgs()...)
	if tty {
		sshArgs = append(sshArgs, "-t")
	} else {
		sshArgs = append(sshArgs, "-o", "BatchMode=yes")
	}
	sshArgs = append(sshArgs, m.SSH, m.shellCommand(base64.RawURLEncoding.EncodeToString(b), tty))
	return exec.CommandContext(ctx, "ssh", sshArgs...)
}

func decodeRPC(arg string) ([]string, error) {
	b, err := base64.RawURLEncoding.DecodeString(arg)
	if err != nil {
		return nil, fmt.Errorf("rpc: %w", err)
	}
	var args []string
	if err := json.Unmarshal(b, &args); err != nil {
		return nil, fmt.Errorf("rpc: %w", err)
	}
	return args, nil
}

func writeJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return summary.WriteFile(path, b)
}
