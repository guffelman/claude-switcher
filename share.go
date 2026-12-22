package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

var sharedItems = []string{
	"settings.json", "CLAUDE.md", "keybindings.json",
	"agents", "commands", "hooks", "rules", "skills", "plugins", "projects",
}

type ShareOptions struct {
	From       string
	Home       string
	NoProjects bool
}

// Share links the shared config from opts.From into dir and seeds dir's
// state file with the source's MCP servers. Anything already in dir is left alone.
func Share(dir string, opts ShareOptions, log io.Writer) error {
	if _, err := os.Stat(opts.From); err != nil {
		return fmt.Errorf("source config: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, item := range sharedItems {
		if item == "projects" && opts.NoProjects {
			continue
		}
		if err := shareItem(filepath.Join(opts.From, item), filepath.Join(dir, item), log); err != nil {
			return fmt.Errorf("sharing %s: %w", item, err)
		}
	}
	return seedState(stateFile(opts.From, opts.Home), stateFile(dir, opts.Home), log)
}

func shareItem(src, dst string, log io.Writer) error {
	fi, err := os.Stat(src)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if cur, err := os.Lstat(dst); err == nil {
		if cur.Mode()&(fs.ModeSymlink|fs.ModeIrregular) == 0 {
			fmt.Fprintf(log, "leaving %s, it exists and is not a link\n", dst)
		}
		return nil
	}
	if fi.IsDir() {
		return linkDir(src, dst)
	}
	return linkFile(src, dst, log)
}

// accountUUID is the logged-in account's id, which Claude Code records as a
// session's owner and checks on resume.
func accountUUID(dir, home string) string {
	b, err := os.ReadFile(stateFile(dir, home))
	if err != nil {
		return ""
	}
	var st struct {
		OAuthAccount struct {
			AccountUUID string `json:"accountUuid"`
		} `json:"oauthAccount"`
	}
	json.Unmarshal(b, &st)
	return st.OAuthAccount.AccountUUID
}

func stateFile(dir, home string) string {
	if samePath(dir, standardDir(home)) {
		return filepath.Join(home, ".claude.json")
	}
	return filepath.Join(dir, ".claude.json")
}

// seedState copies only mcpServers: the rest of the state file holds the
// source account's login and must not leak into another account.
func seedState(src, dst string, log io.Writer) error {
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	b, err := os.ReadFile(src)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var state struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(b, &state); err != nil {
		return fmt.Errorf("%s: %w", src, err)
	}
	if state.MCPServers == nil {
		state.MCPServers = map[string]json.RawMessage{}
	}
	out, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	fmt.Fprintf(log, "seeded %d MCP server(s)\n", len(state.MCPServers))
	return os.WriteFile(dst, out, 0o600)
}

func copyFile(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o600)
}

type knownAccount struct {
	Email string            `json:"emailAddress"`
	Orgs  map[string]string `json:"organizations"`
}

type loginState struct {
	OAuthAccount struct {
		AccountUUID string `json:"accountUuid"`
		OrgUUID     string `json:"organizationUuid"`
		Email       string `json:"emailAddress"`
		OrgName     string `json:"organizationName"`
	} `json:"oauthAccount"`
	KnownAccounts map[string]knownAccount `json:"knownAccounts"`
}

// trustPeers lets dir's login continue sessions started by any account known
// to a profile sharing its history, which is what Claude Code records when
// "Continue, and don't ask again" is picked on its "belongs to another
// account" prompt.
func trustPeers(dir string, peers []string, home string) error {
	path := stateFile(dir, home)
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var self loginState
	if err := json.Unmarshal(raw, &self); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	me := self.OAuthAccount
	history, err := filepath.EvalSymlinks(filepath.Join(dir, "projects"))
	if me.AccountUUID == "" || err != nil {
		return nil
	}

	var rest map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rest); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	var known map[string]json.RawMessage
	var moves map[string]bool
	json.Unmarshal(rest["knownAccounts"], &known)
	json.Unmarshal(rest["approvedAccountMoves"], &moves)
	if known == nil {
		known = map[string]json.RawMessage{}
	}
	if moves == nil {
		moves = map[string]bool{}
	}

	changed := false
	to := "login:" + me.AccountUUID + ":" + me.OrgUUID
	for id, acct := range sharedAccounts(history, peers, home) {
		if _, ok := known[id]; !ok {
			known[id], _ = json.Marshal(acct)
			changed = true
		}
		for org := range acct.Orgs {
			move := "login:" + id + ":" + org + ">" + to
			if move != to+">"+to && !moves[move] {
				moves[move] = true
				changed = true
			}
		}
	}
	if !changed {
		return nil
	}
	state := map[string]any{"knownAccounts": known, "approvedAccountMoves": moves}
	for k, v := range rest {
		if _, ok := state[k]; !ok {
			state[k] = v
		}
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(state); err != nil {
		return err
	}
	return replaceFile(path, out.Bytes())
}

// sharedAccounts collects the logins, current and past, of every profile
// whose history is the store at history.
func sharedAccounts(history string, peers []string, home string) map[string]knownAccount {
	accounts := map[string]knownAccount{}
	add := func(id, email, org, orgName string) {
		a, ok := accounts[id]
		if !ok {
			a = knownAccount{Email: email, Orgs: map[string]string{}}
		}
		if _, ok := a.Orgs[org]; !ok {
			a.Orgs[org] = orgName
		}
		accounts[id] = a
	}
	for _, dir := range peers {
		if h, err := filepath.EvalSymlinks(filepath.Join(dir, "projects")); err != nil || h != history {
			continue
		}
		b, err := os.ReadFile(stateFile(dir, home))
		var st loginState
		if err != nil || json.Unmarshal(b, &st) != nil {
			continue
		}
		if o := st.OAuthAccount; o.AccountUUID != "" {
			add(o.AccountUUID, o.Email, o.OrgUUID, o.OrgName)
		}
		for id, k := range st.KnownAccounts {
			for org, name := range k.Orgs {
				add(id, k.Email, org, name)
			}
		}
	}
	return accounts
}

// replaceFile swaps in the new content whole, so a Claude Code reading the
// file at the same moment never sees half of it.
func replaceFile(path string, b []byte) error {
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func peerDirs(accounts []Account, home string) []string {
	dirs := make([]string, len(accounts))
	for i, a := range accounts {
		dirs[i] = a.ConfigDir(home)
	}
	return dirs
}
