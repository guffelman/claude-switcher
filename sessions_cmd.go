package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/guffelman/claude-switcher/sessions"
	"github.com/guffelman/claude-switcher/summary"
)

const sessionsUsage = `usage: claude-switcher sessions [command]

  (none)                          browse every session, summaries fill in as they finish
  new [machine:]<dir> [--account a] [--git|--no-git] [-- claude options]
                                  start a session there; a missing directory is made, and a new or
                                  empty one gets a git repo unless --no-git
  list [--open] [--json] [--local] [--no-summary] [--model apple|openai|anthropic]
  show <ref>                      details and summary (summarizes it if needed)
  open <ref> [--account a] [--window] [--force]
                                  resume in this terminal, or a new Ghostty window
  rm <ref>                        move a session to the trash
  mv <ref> <dir> [--machine m] [--copy]
                                  file a session under another directory, or machine
  merge <ref> <ref>... [--account a] [--dir d]
                                  start a new session seeded with the others' context
  digest <ref> [--budget bytes]   print the condensed transcript the model reads
  prune [--days n] [--yes]        archive claude.ai sessions idle n days (default 3) on every
                                  profile, so Remote Control stops listing them, and remove
                                  finished background sessions here; transcripts are kept

<ref> is a session id or a unique prefix of one, optionally machine:id.
`

func sessionsCmd(cfg *Config, home string, args []string, out, log io.Writer) error {
	e, err := newEngine(cfg, home)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		if !isTerminal(os.Stdout) {
			args = []string{"list"}
		} else {
			return browse(e)
		}
	}
	cmd, rest := args[0], args[1:]
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	switch cmd {
	case "list":
		return listCmd(ctx, e, rest, out)
	case "new":
		n, err := e.parseNew(rest)
		if err != nil {
			return err
		}
		return e.startNew(ctx, n, log)
	case "show":
		return showCmd(ctx, e, rest, out)
	case "digest":
		fs := flag.NewFlagSet("digest", flag.ContinueOnError)
		budget := fs.Int("budget", digestBudget, "")
		if err := fs.Parse(reorder(rest)); err != nil {
			return err
		}
		return withRef(ctx, e, fs.Args(), 1, func(s []sessions.Session) error {
			if !e.isLocal(s[0]) {
				text, err := e.digest(ctx, s[0])
				fmt.Fprint(out, text)
				return err
			}
			turns, err := readTurns(s[0].Path)
			fmt.Fprint(out, sessions.Condense(turns, *budget))
			return err
		})
	case "rm":
		return withExact(ctx, e, rest, 1, func(s []sessions.Session) error {
			if err := e.remove(ctx, s[0]); err != nil {
				return err
			}
			fmt.Fprintf(log, "moved %s to the trash\n", s[0].ID)
			return nil
		})
	case "mv":
		return mvCmd(ctx, e, rest, log)
	case "open":
		return openCmd(ctx, e, rest)
	case "merge":
		return mergeCmd(ctx, e, rest)
	case "export":
		return withExact(ctx, e, rest, 1, func(s []sessions.Session) error { return sessions.Export(s[0], out) })
	case "import":
		if len(rest) != 1 && len(rest) != 2 {
			return errors.New("usage: sessions import <dir> [<recorded dir>] < export.tar")
		}
		from := ""
		if len(rest) == 2 {
			from = rest[1]
		}
		dir, err := filepath.Abs(expandHome(rest[0], e.home))
		if err != nil {
			return err
		}
		id, err := sessions.Import(os.Stdin, e.homeStore(), dir, from)
		if err == nil {
			fmt.Fprintln(out, id)
		}
		return err
	case "prune":
		return pruneCmd(ctx, e, rest, os.Stdin, out)
	case "help", "-h", "--help":
		_, err := io.WriteString(out, sessionsUsage)
		return err
	}
	return fmt.Errorf("unknown sessions command %q; try claude-switcher sessions help", cmd)
}

func listCmd(ctx context.Context, e *engine, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "")
	local := fs.Bool("local", false, "")
	noSummary := fs.Bool("no-summary", false, "")
	open := fs.Bool("open", false, "")
	provider := fs.String("model", "", "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	summarize := !*noSummary && !*open
	if summarize {
		if err := e.useModel(*provider); err != nil {
			summarize = false
			msg := "summaries off: " + err.Error()
			if *asJSON {
				enc.Encode(sessionEvent{Event: "status", Message: msg})
			} else {
				fmt.Fprintln(out, "·", msg)
			}
		}
	}

	rows := map[string]*sessions.Session{}
	e.run(ctx, *local, summarize, func(ev sessionEvent) {
		if *open && (ev.Event == "summary" || ev.Session != nil && ev.Session.Live == nil) {
			return
		}
		if *asJSON {
			enc.Encode(ev)
			return
		}
		switch ev.Event {
		case "session":
			rows[ev.Key] = ev.Session
			if *open {
				fmt.Fprintf(out, "%-6s ", ev.Session.Live.Status)
			}
			fmt.Fprintln(out, row(*ev.Session))
		case "summary":
			if s := rows[ev.Key]; s != nil && !ev.Stale {
				fmt.Fprintf(out, "  %s  %s: %s\n", s.ID[:8], ev.Summary.Title, ev.Summary.Text)
			}
		case "error":
			fmt.Fprintf(out, "! %s %s %s\n", ev.Machine, ev.Key, ev.Message)
		case "status":
			fmt.Fprintln(out, "·", ev.Message)
		}
	})
	return ctx.Err()
}

func row(s sessions.Session) string {
	return fmt.Sprintf("%s  %-8s %-14s %-28s %s", s.ID[:8], ago(s.ModTime), clipEnd(s.Machine, 14), clipRunes(shortDir(s.Cwd), 28), s.Name())
}

func showCmd(ctx context.Context, e *engine, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	provider := fs.String("model", "", "")
	again := fs.Bool("again", false, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return withRef(ctx, e, fs.Args(), 1, func(list []sessions.Session) error {
		s := list[0]
		entry, ok := e.cache.Get(s.Machine, s.ID)
		if !ok || *again || !entry.Fresh(s.Size, s.ModTime, time.Now()) || entry.Summary.Recent == "" {
			if err := e.useModel(*provider); err != nil {
				return err
			}
			sum, err := e.summarize(ctx, s, *again)
			if err != nil {
				return err
			}
			entry.Summary = sum
		}
		fmt.Fprintf(out, "%s\n%s\n\nid       %s\nmachine  %s\ndir      %s\nbranch   %s\nstarted  %s\nupdated  %s\nprompts  %d, subagents %d, %s\nstatus   %s (by %s, %d parts)\n\n%s\n\nRecently: %s\n",
			entry.Summary.Title, strings.Repeat("─", len([]rune(entry.Summary.Title))), s.ID, s.Machine, s.Cwd, s.Branch,
			s.Started.Local().Format(time.DateTime), s.ModTime.Local().Format(time.DateTime),
			s.Prompts, s.Subagents, humanSize(s.Size), entry.Summary.Status, entry.Summary.Model, entry.Summary.Parts, entry.Summary.Text, entry.Summary.Recent)
		return nil
	})
}

func mvCmd(ctx context.Context, e *engine, args []string, log io.Writer) error {
	fs := flag.NewFlagSet("mv", flag.ContinueOnError)
	machine := fs.String("machine", "", "")
	keep := fs.Bool("copy", false, "")
	if err := fs.Parse(reorder(args, "--copy")); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return errors.New("usage: sessions mv <ref> <dir> [--machine m] [--copy]")
	}
	return withExact(ctx, e, fs.Args()[:1], 1, func(list []sessions.Session) error {
		s := list[0]
		dir, err := e.targetDir(s, *machine, fs.Arg(1))
		if err != nil {
			return err
		}
		if *machine == "" || *machine == s.Machine {
			if *keep {
				return errors.New("--copy only applies when moving to another machine")
			}
			if !e.isLocal(s) {
				m, _ := e.machine(s.Machine)
				_, err := remoteOutput(ctx, m, "sessions", "mv", s.Path, dir)
				return err
			}
			if err := e.checkClosed(s); err != nil {
				return err
			}
			moved, err := sessions.Move(s, dir)
			if err == nil {
				fmt.Fprintf(log, "filed %s under %s\n", moved.ID, dir)
			}
			return err
		}
		if err := e.transfer(ctx, s, *machine, dir); err != nil {
			return err
		}
		if !*keep {
			if err := e.remove(ctx, s); err != nil {
				return fmt.Errorf("copied, but the original was not removed: %w", err)
			}
		}
		fmt.Fprintf(log, "moved %s to %s:%s\n", s.ID, *machine, dir)
		return nil
	})
}

// reorder moves flags after positional arguments to the front, since the
// flag package stops at the first positional one.
func reorder(args []string, bools ...string) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") {
			pos = append(pos, a)
			continue
		}
		flags = append(flags, a)
		isBool := strings.Contains(a, "=") || slices.Contains(bools, a)
		if !isBool && i+1 < len(args) {
			flags = append(flags, args[i+1])
			i++
		}
	}
	return append(flags, pos...)
}

func openCmd(ctx context.Context, e *engine, args []string) error {
	fs := flag.NewFlagSet("open", flag.ContinueOnError)
	account := fs.String("account", "", "")
	window := fs.Bool("window", false, "")
	force := fs.Bool("force", false, "")
	if err := fs.Parse(reorder(args, "--window", "--force")); err != nil {
		return err
	}
	return withRef(ctx, e, fs.Args(), 1, func(list []sessions.Session) error {
		if l := list[0].Live; l != nil && !*force && e.isLocal(list[0]) {
			if name, ok := e.liveTmux(list[0]); ok {
				if *window {
					return attachTmuxWindow(name)
				}
				return attachTmux(name)
			}
			return fmt.Errorf("session %s is already open in claude (pid %d, %s); resuming it twice interleaves two conversations in one file. Use --force to do it anyway", list[0].ID[:8], l.PID, l.Status)
		}
		if *window {
			return e.openWindow(list[0], *account, *force)
		}
		return e.open(ctx, list[0], *account, *force)
	})
}

func mergeCmd(ctx context.Context, e *engine, args []string) error {
	fs := flag.NewFlagSet("merge", flag.ContinueOnError)
	account := fs.String("account", "", "")
	dir := fs.String("dir", "", "")
	provider := fs.String("model", "", "")
	if err := fs.Parse(reorder(args)); err != nil {
		return err
	}
	if fs.NArg() < 2 {
		return errors.New("usage: sessions merge <ref> <ref>... [--account a] [--dir d]")
	}
	return withRef(ctx, e, fs.Args(), fs.NArg(), func(list []sessions.Session) error {
		if err := e.useModel(*provider); err != nil {
			return err
		}
		return e.merge(ctx, list, *account, *dir)
	})
}

// withRef resolves n session refs, then calls fn with them. A ref that
// matches several copies of one session picks the newest copy.
func withRef(ctx context.Context, e *engine, args []string, n int, fn func([]sessions.Session) error) error {
	return refs(ctx, e, args, n, false, fn)
}

// withExact is withRef for commands that change or remove a session: a ref
// matching several copies is refused, and the copy's path must be given.
func withExact(ctx context.Context, e *engine, args []string, n int, fn func([]sessions.Session) error) error {
	return refs(ctx, e, args, n, true, fn)
}

func refs(ctx context.Context, e *engine, args []string, n int, exact bool, fn func([]sessions.Session) error) error {
	if len(args) != n {
		return fmt.Errorf("expected %d session id(s), got %d", n, len(args))
	}
	var list []sessions.Session
	for _, ref := range args {
		s, err := e.resolve(ctx, ref, exact)
		if err != nil {
			return err
		}
		list = append(list, s)
	}
	return fn(list)
}

// resolve finds a session by [machine:]id-prefix or [machine:]transcript path.
func (e *engine) resolve(ctx context.Context, ref string, exact bool) (sessions.Session, error) {
	machine, id := e.host, ref
	if m, rest := splitTarget(ref); m != "" {
		machine, id = m, rest
	}
	var list []sessions.Session
	var err error
	if machine == e.host {
		list, err = e.listLocal()
	} else if m, ok := e.machine(machine); ok {
		list, err = e.listRemote(ctx, m)
	} else {
		return sessions.Session{}, fmt.Errorf("no machine %q; configured: %s", machine, e.machineNames())
	}
	if err != nil && len(list) == 0 {
		return sessions.Session{}, err
	}
	var hits []sessions.Session
	for _, s := range list {
		if s.Path == id || strings.HasPrefix(s.ID, strings.ToLower(id)) {
			hits = append(hits, s)
		}
	}
	if len(hits) == 0 {
		return sessions.Session{}, fmt.Errorf("no session %q on %s", id, machine)
	}
	sortRecent(hits)
	if slices.ContainsFunc(hits, func(s sessions.Session) bool { return s.ID != hits[0].ID }) {
		return sessions.Session{}, fmt.Errorf("%q matches %d sessions; give more of the id", id, len(hits))
	}
	if exact && len(hits) > 1 {
		var paths []string
		for _, h := range hits {
			paths = append(paths, "  "+h.Path)
		}
		return sessions.Session{}, fmt.Errorf("session %s has %d copies; name one by its path:\n%s", hits[0].ID[:8], len(hits), strings.Join(paths, "\n"))
	}
	return hits[0], nil
}

// targetDir makes a move target absolute. A target on this machine is
// resolved against the current directory and ~; a remote one must already
// be absolute or start with ~, which the remote side expands.
func (e *engine) targetDir(s sessions.Session, machine, dir string) (string, error) {
	if machine == "" {
		machine = s.Machine
	}
	if machine != e.host {
		if !filepath.IsAbs(dir) && dir != "~" && !strings.HasPrefix(dir, "~/") {
			return "", fmt.Errorf("give an absolute path on %s, not %q", machine, dir)
		}
		return dir, nil
	}
	return filepath.Abs(expandHome(dir, e.home))
}

func (e *engine) machineNames() string {
	names := []string{e.host}
	for _, m := range e.cfg.Sessions.Machines {
		names = append(names, m.Name)
	}
	return strings.Join(names, ", ")
}

func (e *engine) useModel(override string) error {
	m, err := newModel(e.cfg.Sessions.Model, override)
	if err != nil {
		return err
	}
	e.model = m
	if w := e.cfg.Sessions.Model.Workers; w > 0 {
		e.workers = w
	} else if _, apple := m.(*summary.Apple); !apple {
		e.workers = 4
	}
	return nil
}

func (e *engine) remove(ctx context.Context, s sessions.Session) error {
	if err := e.checkClosed(s); err != nil {
		return err
	}
	if !e.isLocal(s) {
		m, _ := e.machine(s.Machine)
		_, err := remoteOutput(ctx, m, "sessions", "rm", s.Path)
		return err
	}
	if err := sessions.Trash(s); err != nil {
		return err
	}
	return e.cache.Drop(s.Machine, s.ID)
}

// homeStore is where sessions coming from elsewhere are filed: the store of
// the standard ~/.claude account if there is one, else the first account's.
func (e *engine) homeStore() sessions.Store {
	stores := sessions.Discover(e.accountDirs(), nil)
	for _, st := range stores {
		if real, err := filepath.EvalSymlinks(filepath.Join(standardDir(e.home), "projects")); err == nil && st.Dir == real {
			return st
		}
	}
	if len(stores) > 0 {
		return stores[0]
	}
	return sessions.Store{Dir: filepath.Join(standardDir(e.home), "projects")}
}

// transfer copies a session to another machine, filed under dir there.
func (e *engine) transfer(ctx context.Context, s sessions.Session, machine, dir string) error {
	if err := e.checkClosed(s); err != nil {
		return err
	}
	pr, pw := io.Pipe()
	srcErr := make(chan error, 1)
	go func() {
		var err error
		if e.isLocal(s) {
			err = sessions.Export(s, pw)
		} else {
			m, _ := e.machine(s.Machine)
			cmd := remoteCommand(ctx, m, false, "sessions", "export", s.Path)
			cmd.Stdout = pw
			err = cmd.Run()
		}
		pw.CloseWithError(err)
		srcErr <- err
	}()

	var err error
	if machine == e.host {
		_, err = sessions.Import(pr, e.homeStore(), expandHome(dir, e.home), s.Cwd)
	} else if m, ok := e.machine(machine); ok {
		cmd := remoteCommand(ctx, m, false, "sessions", "import", dir, s.Cwd)
		cmd.Stdin = pr
		var stderr strings.Builder
		cmd.Stderr = &stderr
		if err = cmd.Run(); err != nil && stderr.Len() > 0 {
			err = fmt.Errorf("%s: %s", machine, strings.TrimSpace(stderr.String()))
		}
	} else {
		err = fmt.Errorf("no machine %q; configured: %s", machine, e.machineNames())
	}
	pr.CloseWithError(err)
	return errors.Join(err, <-srcErr)
}

// accountFor picks the account to open a session under: the named one, or
// the first whose store holds the session.
func (e *engine) accountFor(s sessions.Session, name string) (Account, sessions.Store, error) {
	accounts := e.accounts()
	if len(accounts) == 0 {
		return Account{}, sessions.Store{}, errors.New("no Claude accounts found")
	}
	var chosen *Account
	if name != "" {
		c := &Config{Accounts: accounts}
		a, err := c.Resolve(name)
		if err != nil {
			return Account{}, sessions.Store{}, err
		}
		chosen = a
	} else if s.Owner != "" {
		for i := range accounts {
			if accountUUID(accounts[i].ConfigDir(e.home), e.home) == s.Owner {
				chosen = &accounts[i]
				break
			}
		}
	}
	for _, st := range sessions.Discover(e.accountDirs(), nil) {
		for _, n := range st.Accounts {
			if chosen == nil && st.Dir == s.Store {
				a, _ := (&Config{Accounts: accounts}).Resolve(n)
				return *a, st, nil
			}
			if chosen != nil && n == chosen.Name {
				return *chosen, st, nil
			}
		}
	}
	if chosen == nil {
		chosen = &accounts[0]
	}
	return *chosen, sessions.Store{Dir: filepath.Join(chosen.ConfigDir(e.home), "projects"), Accounts: []string{chosen.Name}}, nil
}

// open resumes a session in this terminal, copying it into the account's
// store first if that account cannot see it. On another machine, one running
// in tmux there is attached to unless force asks for a second copy.
func (e *engine) open(ctx context.Context, s sessions.Session, account string, force bool) error {
	if !e.isLocal(s) {
		m, _ := e.machine(s.Machine)
		args := []string{"sessions", "open", s.Path}
		if force {
			args = append(args, "--force")
		}
		if account != "" {
			args = append(args, "--account", account)
		}
		return runRemote(ctx, m, args)
	}
	a, st, err := e.accountFor(s, account)
	if err != nil {
		return err
	}
	there := filepath.Join(st.Dir, sessions.ProjectDirName(s.Cwd), s.ID+".jsonl")
	if _, err := os.Stat(there); st.Dir != s.Store && err != nil {
		if _, err := sessions.CopyTo(s, st, s.Cwd); err != nil {
			return fmt.Errorf("copying into %s: %w", a.Name, err)
		}
	}
	if err := os.Chdir(s.Cwd); err != nil {
		return fmt.Errorf("the session's directory is gone (%w); file it elsewhere with: claude-switcher sessions mv %s <dir>", err, s.ID[:8])
	}
	return start(e.cfg.accountProfile(a), []string{"--resume", s.ID}, e.home, os.Stderr)
}

// openWindow resumes a session in a new Ghostty window, leaving this terminal alone.
func (e *engine) openWindow(s sessions.Session, account string, force bool) error {
	if runtime.GOOS != "darwin" {
		return errors.New("--window needs macOS and Ghostty")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	ref := s.Machine + ":" + s.ID
	args := []string{"-na", "Ghostty", "--args", "-e", exe, "sessions", "open", ref}
	if account != "" {
		args = append(args, "--account", account)
	}
	if force {
		args = append(args, "--force")
	}
	if out, err := exec.Command("open", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("opening Ghostty: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

const mergeTail = 4000

// merge starts a new session whose first message carries each session's
// summary and the end of its conversation. The originals are left as they are.
func (e *engine) merge(ctx context.Context, list []sessions.Session, account, dir string) error {
	var b strings.Builder
	b.WriteString("# Earlier sessions being continued\n")
	for i, s := range list {
		entry, ok := e.cache.Get(s.Machine, s.ID)
		if !ok {
			sum, err := e.summarize(ctx, s, false)
			if err != nil {
				return fmt.Errorf("summarizing %s: %w", s.ID[:8], err)
			}
			entry.Summary = sum
		}
		text, err := e.digest(ctx, s)
		if err != nil {
			return err
		}
		if len(text) > mergeTail {
			text = "…" + strings.ToValidUTF8(text[len(text)-mergeTail:], "")
		}
		fmt.Fprintf(&b, "\n## Session %d: %s\nid %s on %s, dir %s, branch %s\n\n%s\n\nEnd of that conversation:\n%s\n",
			i+1, entry.Summary.Title, s.ID, s.Machine, s.Cwd, s.Branch, entry.Summary.Text, text)
	}

	first := list[0]
	if dir == "" {
		dir = first.Cwd
	}
	if !e.isLocal(first) && dir == first.Cwd {
		return errors.New("the first session is on another machine; pass --dir with a directory here")
	}
	a, _, err := e.accountFor(first, account)
	if err != nil {
		return err
	}
	if err := os.Chdir(dir); err != nil {
		return err
	}
	seed, err := e.writeSeed(b.String())
	if err != nil {
		return err
	}
	prompt := "Read " + seed + ": it holds the summaries and endings of earlier sessions I'm continuing. Then give me a two-line recap of the combined state and wait for my next instruction."
	return start(e.cfg.accountProfile(a), []string{prompt}, e.home, os.Stderr)
}

// writeSeed keeps merge context out of argv, where other local users could
// read it, in a file only this user can open.
func (e *engine) writeSeed(text string) (string, error) {
	dir := filepath.Join(e.cacheDir, "merges")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "merge-*.md")
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(text)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return f.Name(), err
}

func ago(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d < 60*24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
	return t.Local().Format("2006-01")
}

func shortDir(p string) string {
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(p, home) {
		p = "~" + p[len(home):]
	}
	return p
}

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return "…" + string(r[len(r)-n+1:])
}

func clipEnd(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d B", n)
}
