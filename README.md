# claude-switcher

Run [Claude Code](https://docs.claude.com/en/docs/claude-code) under several accounts on one machine, each with its own login, while sharing your settings, skills, agents, hooks and session history between them.

Each account gets its own config dir (`~/.claude-<name>`), and claude-switcher launches `claude` with `CLAUDE_CONFIG_DIR` pointed at it. Typing `claude` in a terminal asks which account to use; `workclaude`-style shortcuts skip the question.

```
$ claude
1) work           me@company.example               w
2) personal       me@home.example                  p
account: w
```

A single static binary for macOS, Linux and Windows. No dependencies.

## Install

Download the archive for your platform from [Releases](https://github.com/guffelman/claude-switcher/releases), extract it and put `claude-switcher` somewhere on your `PATH`.

The binaries are not notarized. On macOS, if Gatekeeper blocks the first run, clear the download flag with `xattr -d com.apple.quarantine claude-switcher`.

Or with Go 1.23+:

```
go install github.com/guffelman/claude-switcher@latest
```

## Set up

Add your accounts. Your existing `~/.claude` can stay as one of them:

```
claude-switcher add personal --dir ~/.claude --label me@home.example --alias p
claude-switcher add work --label me@company.example --alias w
```

`add` creates `~/.claude-work`, links your shared config into it from `~/.claude` and copies over your MCP servers (but not your login). Then sign in once:

```
claude-switcher run work      # then /login inside Claude
```

Hook it into your shell so `claude` shows the menu and the shortcuts exist:

| Shell | Add to |
| --- | --- |
| zsh | `~/.zshrc`: `eval "$(claude-switcher init zsh)"` |
| bash | `~/.bashrc`: `eval "$(claude-switcher init bash)"` |
| fish | `~/.config/fish/config.fish`: `claude-switcher init fish \| source` |
| PowerShell | `$PROFILE`: `claude-switcher init powershell \| Out-String \| Invoke-Expression` |

Open a new shell after adding or removing accounts so the shortcuts update.

## Use

| Command | Does |
| --- | --- |
| `claude [args]` | menu, then Claude as that account |
| `workclaude [args]`, `wclaude [args]` | Claude as `work`, no menu (one per name and alias) |
| `claude-switcher run <account> [args]` | same, by name, alias or menu number |
| `claude-switcher list` | accounts and their config dirs |
| `claude-switcher share <account>` | link shared config into an account again, e.g. after adding a skills dir |
| `claude-switcher remove <account>` | forget an account; its dir is kept |

The menu is skipped when `CLAUDE_CONFIG_DIR` is already set, when stdin or stdout is not a terminal, and for one-shot flags (`-p`, `--print`, `--version`, `--help`), so scripts and pipes keep working. In those cases Claude runs with your environment unchanged.

## What is shared

These are linked from the source config (default `~/.claude`, change it with `--from`):

`settings.json`, `CLAUDE.md`, `keybindings.json`, `agents/`, `commands/`, `hooks/`, `rules/`, `skills/`, `plugins/`, `projects/`

`projects/` holds session history and per-project memory, so a conversation started under one account can be resumed under another. Pass `--no-projects` to `add` or `share` to keep it separate.

Anything that already exists in the account dir is left alone. Logins and the rest of `.claude.json` are never shared, but `settings.json` is: if it holds an API key, an `apiKeyHelper` or credentials in `env`, every account gets them. Keep those in an account's own `settings.local.json` instead.

On Windows, folders are shared with directory junctions, which need no admin rights. Files are symlinked when Windows allows it (Developer Mode) and copied otherwise; a copied file does not pick up later edits, and `share` says so when it copies.

## Configuration

Accounts live in `~/.config/claude-switcher/accounts.json` (`$XDG_CONFIG_HOME` is honored; `%AppData%\claude-switcher\accounts.json` on Windows):

```json
{
  "accounts": [
    { "name": "personal", "label": "me@home.example", "dir": "~/.claude", "aliases": ["p"] },
    { "name": "work", "label": "me@company.example", "aliases": ["w"] }
  ]
}
```

Names and aliases start with a letter and use lowercase letters, digits and `_`, since each one becomes a shell command. `dir` defaults to `~/.claude-<name>`. The standard `~/.claude` is special: claude-switcher unsets `CLAUDE_CONFIG_DIR` for it, so Claude keeps using `~/.claude.json` as before.

| Variable | Effect |
| --- | --- |
| `CLAUDE_SWITCHER_CONFIG` | path to the accounts file |
| `CLAUDE_SWITCHER_CLAUDE` | path to the `claude` binary, if it is not on `PATH` |

## License

MIT
