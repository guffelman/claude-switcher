package main

import (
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
