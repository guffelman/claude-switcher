package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

const pruneWidth = 8

var cloudHTTP = &http.Client{Timeout: 30 * time.Second}

// localSession is one row of `claude agents --json --all`.
type localSession struct {
	ID        string `json:"id"`
	PID       int    `json:"pid"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	StartedAt int64  `json:"startedAt"`
}

func (s localSession) started() time.Time { return time.UnixMilli(s.StartedAt) }

// pruneTarget is one config dir: profiles that share a dir share a login.
type pruneTarget struct {
	names   []string
	account Account
	cloud   []cloudSession
	done    []localSession
	running int
	err     error
}

func (t pruneTarget) label() string { return strings.Join(t.names, "/") }

func pruneCmd(ctx context.Context, e *engine, args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("prune", flag.ContinueOnError)
	days := fs.Int("days", 3, "")
	yes := fs.Bool("yes", false, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *days < 1 {
		return errors.New("--days must be at least 1")
	}
	cutoff := time.Now().Add(-time.Duration(*days) * 24 * time.Hour)
	targets := e.pruneTargets()

	var wg sync.WaitGroup
	for i := range targets {
		wg.Go(func() { targets[i].gather(ctx, e.home, cutoff) })
	}
	wg.Wait()

	clouds, dones := 0, 0
	for _, t := range targets {
		clouds += len(t.cloud)
		dones += len(t.done)
		printTarget(out, t)
	}
	if clouds+dones == 0 {
		fmt.Fprintf(out, "nothing idle for more than %d days\n", *days)
		return nil
	}
	if !*yes {
		if !isTerminal(os.Stdin) {
			fmt.Fprintln(out, "run again with --yes to archive and remove these")
			return nil
		}
		fmt.Fprintf(out, "archive %d cloud session(s) and remove %d finished background session(s)? [y/N] ", clouds, dones)
		line, _ := bufio.NewReader(in).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			return nil
		}
	}
	return applyPrune(ctx, targets, e.home, out)
}

func (e *engine) pruneTargets() []pruneTarget {
	var targets []pruneTarget
	for _, a := range e.accounts() {
		dir := a.ConfigDir(e.home)
		i := slices.IndexFunc(targets, func(t pruneTarget) bool { return samePath(t.account.ConfigDir(e.home), dir) })
		if i < 0 {
			targets = append(targets, pruneTarget{account: a})
			i = len(targets) - 1
		}
		targets[i].names = append(targets[i].names, a.Name)
	}
	return targets
}

func (t *pruneTarget) gather(ctx context.Context, home string, cutoff time.Time) {
	dir := t.account.ConfigDir(home)
	if tok, err := readCreds(dir, home); err != nil {
		t.err = err
	} else {
		c := cloudClient{base: cloudAPI, token: tok.AccessToken, org: tok.OrgUUID, http: cloudHTTP}
		list, err := c.list(ctx)
		t.cloud, t.err = staleCloud(list, cutoff), err
	}

	local, err := localSessions(t.account, home)
	if err != nil {
		t.err = errors.Join(t.err, err)
		return
	}
	for _, s := range local {
		switch {
		case s.Kind == "background" && s.PID == 0 && s.started().Before(cutoff):
			t.done = append(t.done, s)
		case s.PID != 0 && s.started().Before(cutoff):
			t.running++
		}
	}
}

func localSessions(a Account, home string) ([]localSession, error) {
	cmd, err := claudeCommand(context.Background(), a, home, "agents", "--json", "--all")
	if err != nil {
		return nil, err
	}
	b, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("claude agents: %w", err)
	}
	var list []localSession
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("claude agents: unexpected output: %.80s", b)
	}
	return list, nil
}

func printTarget(out io.Writer, t pruneTarget) {
	fmt.Fprintf(out, "%s: %d cloud, %d finished background", t.label(), len(t.cloud), len(t.done))
	if t.running > 0 {
		fmt.Fprintf(out, ", %d older session(s) still running here, left alone", t.running)
	}
	fmt.Fprintln(out)
	if t.err != nil {
		fmt.Fprintf(out, "  skipped: %v\n", t.err)
	}
	for _, s := range t.cloud {
		fmt.Fprintf(out, "  cloud  %-5s %s\n", ago(s.lastActive()), clipRunes(s.Title, 70))
	}
	for _, s := range t.done {
		fmt.Fprintf(out, "  local  %-5s %s\n", ago(s.started()), clipRunes(s.Name, 70))
	}
}

// applyPrune archives and removes in a few parallel queues; each call is
// independent, and a failure is reported without stopping the rest.
func applyPrune(ctx context.Context, targets []pruneTarget, home string, out io.Writer) error {
	type job struct {
		label string
		run   func() error
	}
	var jobs []job
	for _, t := range targets {
		if len(t.cloud) > 0 {
			tok, err := readCreds(t.account.ConfigDir(home), home)
			if err != nil {
				fmt.Fprintf(out, "%s: %v\n", t.label(), err)
				continue
			}
			c := cloudClient{base: cloudAPI, token: tok.AccessToken, org: tok.OrgUUID, http: cloudHTTP}
			for _, s := range t.cloud {
				jobs = append(jobs, job{t.label() + " cloud " + s.Title, func() error { return c.archive(ctx, s.ID) }})
			}
		}
		for _, s := range t.done {
			jobs = append(jobs, job{t.label() + " local " + s.Name, func() error {
				cmd, err := claudeCommand(ctx, t.account, home, "rm", s.ID)
				if err != nil {
					return err
				}
				if b, err := cmd.CombinedOutput(); err != nil {
					return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(b)))
				}
				return nil
			}})
		}
	}

	queue := make(chan job)
	var mu sync.Mutex
	var failed []string
	var wg sync.WaitGroup
	for range pruneWidth {
		wg.Go(func() {
			for j := range queue {
				if err := j.run(); err != nil {
					mu.Lock()
					failed = append(failed, fmt.Sprintf("%s: %v", clipRunes(j.label, 60), err))
					mu.Unlock()
				}
			}
		})
	}
	for _, j := range jobs {
		queue <- j
	}
	close(queue)
	wg.Wait()

	fmt.Fprintf(out, "done: %d of %d\n", len(jobs)-len(failed), len(jobs))
	for _, f := range failed {
		fmt.Fprintln(out, "  failed", f)
	}
	if len(failed) > 0 {
		return fmt.Errorf("%d failed", len(failed))
	}
	return nil
}

// claudeCommand runs the real claude binary as the account.
func claudeCommand(ctx context.Context, a Account, home string, args ...string) (*exec.Cmd, error) {
	h := currentHost(home)
	path, err := commandPath("claude", h)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = envFor(a, h.environ, home)
	return cmd, nil
}
