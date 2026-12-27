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

Or with Go 1.25+:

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
claude-switcher login work
```

Hook it into your shell so `claude` shows the menu and the shortcuts exist:

| Shell | Add to |
| --- | --- |
| zsh | `~/.zshrc`: `eval "$(claude-switcher init zsh)"` |
| bash | `~/.bashrc`: `eval "$(claude-switcher init bash)"` |
| fish | `~/.config/fish/config.fish`: `claude-switcher init fish \| source` |
| PowerShell | `$PROFILE`: `claude-switcher init powershell \| Out-String \| Invoke-Expression` |

Every profile and alias also gets a `<name>claude` command, written as a small script next to the `claude-switcher` binary (set `"shimDir"` in the config to put them elsewhere). They appear and disappear as you add and remove them, with no new shell needed. A file of the same name that claude-switcher did not write is left alone.

## Use

| Command | Does |
| --- | --- |
| `claude [args]` | menu, then Claude as that profile or alias |
| `workclaude [args]`, `wclaude [args]` | Claude as `work`, no menu (one per profile and alias) |
| `claude-switcher run [--mux m] [--model id] [--safe] [--rc\|--no-rc] <name> [args]` | same, by profile, alias or menu number |
| `claude-switcher edit <profile> [--label t] [--provider p] [--model id] [--mux m] [--rc on\|off]` | change a profile; with no flags, in a terminal, pick from lists |
| `claude-switcher alias [add\|edit\|remove] <name>` | manage aliases (below); with no arguments, list them |
| `claude-switcher status` | every profile's login, plan and when the login expires |
| `claude-switcher login <profile>`, `logout <profile>` | sign a profile in or out (`claude auth login` as that profile; `--console`, `--sso` and `--email` pass through) |
| `claude-switcher model [add\|remove] <name> [id]` | short names for model ids; with no arguments, list them |
| `claude-switcher providers` | the programs and model servers profiles can use |
| `claude-switcher list` | profiles and their config dirs |
| `claude-switcher share <profile>` | link shared config into a profile again, e.g. after adding a skills dir |
| `claude-switcher remove <profile>` | forget a profile and its aliases; its dir is kept |
| `claude-switcher sessions` | browse, summarize and manage sessions (below) |

`--model <id>` and `--safe` also work among Claude's own arguments, so `localclaude --model qwen --safe` works like `run`: `--model` picks the provider's model for this launch (checked against what a local server serves) and `--safe` keeps permission prompts on a provider that skips them.

The menu has one row per profile: its account, login state and time left, provider and model, multiplexer, and its aliases. Type to filter (a profile, alias, menu number or email); typing an alias exactly and pressing `enter` launches that alias. `tab` changes the multiplexer for this launch, `ctrl+s` keeps permission prompts for this launch, `ctrl+e` edits the profile, `ctrl+l` / `ctrl+o` log it in or out and `ctrl+r` checks logins again.

The menu is skipped when `CLAUDE_CONFIG_DIR` is already set, when stdin or stdout is not a terminal, and for one-shot flags (`-p`, `--print`, `--version`, `--help`), so scripts and pipes keep working. In those cases Claude runs with your environment unchanged.

## Profiles and providers

A profile is a config dir with one provider, an optional default model and an optional multiplexer. Profiles may share a config dir, so a local-model profile can keep the same settings and history as a Claude one:

```
claude-switcher add local --dir ~/.claude --provider omlx --label "Tiel on oMLX"
claude-switcher edit work --model opus --mux tmux
```

| Provider | Runs | Notes |
| --- | --- | --- |
| `claude` (default) | Claude Code | the profile's own login |
| `omlx` | Claude Code against a local oMLX server at `http://127.0.0.1:8000` | starts oMLX when it is not running, and checks that it serves the model |
| `mlxvlm` | Claude Code against a local [mlx-vlm](https://github.com/Blaizzy/mlx-vlm) server at `http://127.0.0.1:8012` | starts `mlx_vlm.server` 0.8.4 through `uvx` when it is not running, serving every model under `~/.omlx/models` and the Hugging Face cache; the model id is the model's full path, and it loads on the first request. Claude Code compacts at 131072 tokens |
| `openclaude` | [OpenClaude](https://github.com/Gitlawb/openclaude), if installed | uses its own `/provider` setup unless the provider sets `baseURL` |

Add your own, or replace a built-in, in the config's `providers` list:

```json
"providers": [
  {"name": "omlx", "command": "claude", "api": "anthropic", "baseURL": "http://127.0.0.1:8000",
   "model": "Tiel-Coder-35B", "context": 131072, "skipPermissions": true,
   "start": ["/Applications/oMLX.app/Contents/MacOS/omlx-cli", "start"]},
  {"name": "lmstudio", "command": "openclaude", "api": "openai", "baseURL": "http://localhost:1234/v1"}
]
```

`api: anthropic` points Claude Code at an Anthropic-compatible server (`ANTHROPIC_BASE_URL`, every model slot set to the launch's model, nonessential traffic off, `context` as the compaction window). `api: openai` sets the `OPENAI_*` variables OpenClaude reads. `apiKeyEnv` names a variable holding the server's key; without one a configured server gets the placeholder `local`, and real `ANTHROPIC_API_KEY` and `OPENAI_API_KEY` values are never sent to it. A `start` command may launch the server and exit (as `omlx-cli start` does) or be the server itself (as `mlx_vlm.server` is): either way it runs in the background, in its own session so it outlives the terminal, with its output in the user cache dir (`claude-switcher/<provider>.log`, under `~/Library/Caches` on macOS). While one start is still coming up, other launches of the same provider wait for it instead of starting a second server. A leading `~/` in its arguments is your home dir. The server keeps running after Claude exits. `skipPermissions` starts Claude Code with `--dangerously-skip-permissions` unless the launch uses `--safe`. `env` adds variables, `args` goes before your own arguments, and `configVar` names the variable that receives the profile's config dir (Claude Code's `CLAUDE_CONFIG_DIR` by default; none for other programs).

## Aliases

An alias is another name for a profile, with its own default model if you give it one. The model a launch uses is the first of: `--model`, the alias's model, the profile's model, the provider's model.

```
claude-switcher alias add w --profile work
claude-switcher alias add wopus --profile work --model opus
claude-switcher alias add qwen --profile local --model Qwen3.8-27B-MLX-4bit
claude-switcher add vlm --dir ~/.claude --provider mlxvlm
claude-switcher alias add un --profile vlm --model ~/.omlx/models/MiniCPM5-15B-A2.5B-Uncensored-Abliterated-MLX-4bit
claude-switcher alias edit qwen --model ""
claude-switcher alias remove wopus
claude-switcher alias
```

Options after `--` are added to every launch of the alias, before anything you type, so what you type wins. `--model` and `--safe` among them work as above:

```
claude-switcher alias add abl --profile local -- --model huihui
claude-switcher alias edit abl --            # clear the options
```

In a terminal, `add` and `edit` ask for anything you leave out: pick the profile and the model (listed from the profile's provider) from filterable lists. Adding a name that exists, or editing or removing one that does not, is an error that names the closest match.

## Tasks

A task is a set of options for one kind of work, usable with any profile or alias. Put `<name>.json` (Claude Code settings, for example which plugins are on) and `<name>.md` (instructions added to the system prompt) in `~/.config/claude-switcher/tasks`; either one is enough.

```
claude --task web
workclaude --task web
claude-switcher alias add web --profile work -- --task web
```

This keeps the shared `CLAUDE.md` and plugin list short: turn a plugin off in `settings.json` and on in the tasks that need it.

## Model names

Short names for long model ids work anywhere a model is given: `--model`, an alias's or profile's model, or an alias's options.

```
claude-switcher model add fable5 claude-fable-5-2
claude-switcher model add huihui vanch007--Huihui-Qwen3.6-35B-A3B-abliterated-mlx-4bit
claude-switcher model remove fable5
claude-switcher model
```

## Multiplexers

`"mux"` in the config sets the default: `tmux`, `zellij`, `screen`, [`zmx`](https://github.com/neurosnap/zmx) or `none` (the default). A profile can set its own, `tab` in the menu changes it for one launch, and `CLAUDE_SWITCHER_MUX` or `run --mux` overrides both. claude-switcher never installs one: if the chosen multiplexer is missing, inside a session of the same multiplexer, without a terminal, or for one-shot flags such as `-p`, Claude runs directly.

Each launch gets its own session, named `claude-<dir>-<pid>`. In tmux the pane gets exactly the launching environment, even when the tmux server was started earlier with other variables (such as another profile's `CLAUDE_CONFIG_DIR`). The environment travels in a private temporary file that the pane reads and deletes, never on a command line where `ps` would show it.

### Reloading a session

```
claude-switcher reload <session id>   # one session, by id, id prefix or tmux session name
claude-switcher reload --all          # every session claude-switcher started in tmux
! claude-switcher reload              # typed inside Claude: this session
```

This restarts Claude in the same tmux pane and conversation, so new settings, plugins and Claude versions load while your window stays open. The model, permission mode, launch options and environment carry over. A session with no window open reloads when you next open it, because Claude checks whether the terminal can draw pictures only at startup. A session reloads only when Claude is idle, no background command is running and its prompt is empty; until then `reload` waits, or skips it with `--no-wait`. Run inside a session it reloads, it waits in the background. macOS and Linux only.

### Images in replies

The `inline-images` mod in `mods/` draws the images a reply names under the reply, in Ghostty or kitty. On macOS clicking a picture opens it in Preview. On Linux, including over SSH, `claude-switcher` must be on your `PATH`, and HEIC and SVG files are not drawn. Inside tmux Claude Code sends the mounted pictures again whenever the window gains focus, so the mod mounts only the ones on screen and keeps each under 100 KB, using `claude-switcher` from your `PATH` to cut colors before size. 

GIFs play three times by themselves, then stop. Videos (mp4, m4v, mov, webm, mkv, avi) show their first frame until you click them; click again to pause. There is no sound. Both need `ffmpeg` and `claude-switcher` on your `PATH`. A separate `claude-switcher video-frames` process decodes them at 10 frames a second and keeps each frame under 30 KB, by lowering its resolution when it has to. At most two play at once, nothing plays off screen, and frames pause while you type.

Pictures draw in Ghostty or kitty directly, inside tmux and inside zmx. After you reattach a zmx session they stay blank until you press Ctrl+L. They do not draw in screen, or in zellij until it supports [Unicode placeholders](https://github.com/zellij-org/zellij/issues/5530); the paths still show there.

Install it once:

```
claude plugin marketplace add /path/to/claude-switcher
claude plugin install inline-images@claude-switcher
```

tmux only keeps the session alive: sessions started by claude-switcher have no tmux shortcuts, menus or status bar, so every key and click goes to Claude. Scrolling and your own left-click bindings from `~/.tmux.conf` still work. In fullscreen Claude does the highlighting and copying; outside it (`/tui default`) tmux still does. Close the window to leave a session running, and open it again from the menu or with `claude-switcher sessions open <ref>`. `claude-switcher reload` brings older sessions up to date.

tmux sessions started by claude-switcher turn on `allow-passthrough` and `focus-events`, which the pictures need. With `allow-passthrough`, programs in the session can send escape sequences straight to the terminal. A session started before this needs both options set, a detach and attach, and a restart of Claude.

## Remote Control

Claude Code's Remote Control lets you drive a session on this computer from claude.ai/code or the Claude app. It needs a Claude account login, so it applies only to profiles on the `claude` provider; on a local provider claude-switcher says so and launches without it.

`add --rc` or `edit <profile> --rc on` turns it on for every interactive launch of a profile; `--rc` among an alias's options turns it on for that alias, and `--rc` or `--no-rc` at launch decides for one run. Claude then starts with `--remote-control <dir>`. Unless a multiplexer was picked for the launch, such a session runs in tmux, so it keeps going when you close the terminal; the sessions browser reattaches to it.

`claude-switcher rc <profile> [dir]` runs a Remote Control server, `claude remote-control`, in a detached tmux session named `rc-<profile>-<dir>`, from which you can start new sessions in that directory from your phone. Options after `--` go to `claude remote-control` (`-- --spawn worktree`). `claude-switcher rc` lists running servers and `rc stop <profile> [dir]` ends one. Run `claude` once in a directory you have not trusted yet, or attach to the server's tmux session to answer the trust question. Servers do not survive a reboot.

## What is shared

These are linked from the source config (default `~/.claude`, change it with `--from`):

`settings.json`, `CLAUDE.md`, `keybindings.json`, `agents/`, `commands/`, `hooks/`, `rules/`, `skills/`, `plugins/`, `projects/`

`projects/` holds session history and per-project memory, so a conversation started under one account can be resumed under another. Claude Code normally stops such a resume to ask whether to copy the session to the new account; each launch records the logins of profiles sharing `projects/` as approved moves in the profile's `.claude.json`, the same as picking "Continue, and don't ask again", so the resume goes straight through. Pass `--no-projects` to `add` or `share` to keep it separate.

Anything that already exists in the account dir is left alone. Logins and the rest of `.claude.json` are never shared, but `settings.json` is: if it holds an API key, an `apiKeyHelper` or credentials in `env`, every account gets them. Keep those in an account's own `settings.local.json` instead.

On Windows, folders are shared with directory junctions, which need no admin rights. Files are symlinked when Windows allows it (Developer Mode) and copied otherwise; a copied file does not pick up later edits, and `share` says so when it copies.

## Sessions

`claude-switcher sessions` lists every Claude Code session it can find: each account's `projects/` dir, other session stores under your home dir (such as a config dir a tool keeps inside a repo), and any machines you configure. Summaries are written by a model and fill in while you browse. The first run reads everything; after that only new or changed sessions are summarized again, and a session still being written keeps its old summary until it has been quiet for ten minutes.

```
Sessions 40 (+2285 automated, h shows)  summarizing · 12 summarized, 28 to go · apple · open as auto
    you     claude  machine  directory            session
  ✓ 2h      2h      mac      ~/code/uploader      Retry uploads with backoff
  … 3h      1h      mac      …/site/web/admin     Fix the login redirect
  · 1d      1d      desktop  ~/src/game           Shader cache rebuild
```

A `●` marks a session a running `claude` has open: blue while it works, yellow when it is idle and waiting for you, purple at a shell prompt. Titles in yellow are waiting on you: open and idle, or closed with Claude having the last word on work its summary calls unfinished. `you` is the time since your last prompt and `claude` the time since Claude's last reply. Long directories keep their last folders; point the mouse at one to scroll the whole path. The pane below the list shows the selected session's summary and a separate summary of where it ended.

| Key | Does |
| --- | --- |
| `enter` | resume the session here, as the account shown in the header |
| `w` | resume it in a new Ghostty window (macOS) |
| `t` | read the conversation, scrolled to the end |
| `i` | inbox: only sessions waiting on you |
| `s` | sort by recent activity, project (rows grouped by directory), machine or size |
| `a` | cycle the account to open as; `auto` uses the account that owns the session |
| `space`, `M` | mark sessions, then merge them: a new session starts with each one's summary and the end of its conversation. The originals are kept |
| `n` | start a new session: pick the machine, the directory (`tab` completes, or type a new one) and whether to start a git repo |
| `m` | move: file the session under another directory, or `machine:/dir` to move it to another machine |
| `d` | move the session to the trash |
| `r` | summarize again |
| `h` | show or hide automated runs (`claude -p` and SDK sessions) |
| `/` | fuzzy search: every word must match the title, directory, machine, id or branch (letters in order, gaps allowed), or appear in the summaries; best matches first |
| mouse | click to select, wheel to scroll, hover a directory to read all of it |

The same actions work from the command line, where `<ref>` is a session id or a unique prefix, optionally `machine:id`:

```
claude-switcher sessions new [machine:]<dir> [--account a] [--git|--no-git] [-- claude options]
claude-switcher sessions list [--open] [--json] [--local] [--no-summary] [--model apple|openai|anthropic]
claude-switcher sessions show <ref>
claude-switcher sessions open <ref> [--account a] [--window]
claude-switcher sessions mv <ref> <dir> [--machine m] [--copy]
claude-switcher sessions merge <ref> <ref>... [--account a] [--dir d]
claude-switcher sessions rm <ref>
claude-switcher sessions digest <ref>
claude-switcher sessions prune [--days n] [--yes]
```

Sessions open in a running `claude` cannot be trashed or moved, since Claude keeps writing to them. Opening one that runs in a tmux session on this machine attaches to that session (`enter` here, `w` in a new Ghostty window, switching client when already inside tmux) instead of resuming a second copy; opening one that runs outside tmux asks first (`--force` on the command line). Opening a session as an account that cannot see it copies it into that account's store first. Moving a session rewrites the working directory it records, so `claude --resume` picks it up from the new place.

`new` starts Claude in a directory, making it if it is missing. A new or empty directory outside any repo gets a git repo; `--no-git` skips that, and `--git` starts one in a directory that already has files. Your home directory never becomes a repo. Without `--account` it asks which profile to use, on the machine the session runs on. `list --open` shows only the sessions a running `claude` has open.

`prune` clears Remote Control and claude.ai/code of sessions nobody is attached to. For every logged-in profile it lists the claude.ai sessions still marked active, not connected, and quiet for `--days` (default 3), plus finished background sessions on this Mac, then asks before archiving them in claude.ai and running `claude rm` on the background ones. Archived sessions can be restored in claude.ai, and local transcripts stay, so `claude --resume` still finds them. Sessions still running here are counted, never stopped. A profile whose login token has expired is skipped until it is started once. The claude.ai calls are the ones Claude Code itself makes, not a published API, so a Claude Code update may change them.

`list --json` prints one JSON object per line: `session` events as sessions are found, `summary` events as summaries finish (`stale` marks an older summary of a session that has changed since), `error`, `status`, `listed` once every machine has answered, and `done`. Other clients can run it over ssh.

### Summary models

Interactive sessions are summarized before automated ones, newest first. A long session is read in parts that are noted separately and then combined, so the whole conversation counts, not only its start.

| Provider | Setup |
| --- | --- |
| `apple` (default) | the on-device Apple Intelligence model, macOS 26 or later. Build the helper next to `claude-switcher`: `swiftc -O fm/main.swift -o claude-switcher-fm` |
| `openai` | any OpenAI-compatible server, local or not: Ollama, llama.cpp, LM Studio, vLLM. Set `baseURL` and `model` |
| `anthropic` | the Claude API, using `ANTHROPIC_API_KEY` or your `ant auth login` profile. `model` defaults to `claude-opus-5-5` |

With a model on this machine, summarizing pauses while macOS reports memory pressure above normal.

### Other machines

A machine needs a current `claude-switcher` installed and ssh key access. Connect to it with `ssh` once first, so its host key is known.

```
claude-switcher machine add desktop me@desktop.lan
claude-switcher machine add devbox me@devbox --as agent   # sessions belong to another user there
claude-switcher machine                                   # list them and check each one
claude-switcher sessions list --open
claude-switcher sessions new desktop:src/idea
```

`machine add` finds the command there and saves the machine only when it answers. `--as` runs it through `sudo` as that user, without a password. Sessions are listed and read over ssh, and summarized on the machine you run the command on. Opening one that runs in tmux there attaches to it. A session started or resumed over ssh runs in tmux unless that machine's config picks something else, so it keeps going when you disconnect. A directory that is not absolute is taken from the home directory there.

On macOS and Linux the ssh connection to each machine is shared and stays open for 10 minutes, so a key that asks for a touch asks once. The config keeps machines under `sessions`:

```json
{
  "accounts": [ ... ],
  "sessions": {
    "model": { "provider": "openai", "baseURL": "http://localhost:11434/v1", "model": "qwen3:8b" },
    "machines": [ { "name": "desktop", "ssh": "me@desktop.lan", "command": "~/.local/bin/claude-switcher", "runAs": "agent" } ],
    "stores": [ "~/work/tool/config/projects" ],
    "ignore": [ "~/.other-tool" ]
  }
}
```

`ignore` hides session stores found under those folders, such as another app's. Stores of your own profiles and those in `stores` are always listed.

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
