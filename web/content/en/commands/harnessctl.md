---
title: "harnessctl"
description: "Guard for Claude Code on your workstation: confirmed edits to the agent harness, a hook that confines tool calls, and time-limited exceptions."
status: "All setups"
weight: 50
---

`harnessctl` guards a Claude Code installation on your workstation. It covers three areas:

- Edits to the harness (the files that steer the agent: rules, skills, hooks, settings and instructions) after you allow them in a confirmation window.
- The account guard, a `PreToolUse` hook that Claude Code runs before each tool call: it keeps the agent inside the project folder and denies it direct writes to the harness.
- A registry of exceptions: folders outside the project that you open to the agent for 30 days at most.

It applies to every setup, the [workstation](../../setups/workstation/) one included. It is a tool published on its own, the `heysusan/harnessctl` repository (Go module `github.com/heysusan/harnessctl`), whose code lives in the `harnessctl/` folder of `heysusan/susan-dev`. Its messages and confirmation windows are in English.

## Install

`harnessctl` installs as a binary, `~/.local/bin/harnessctl`, not as a link to a clone: a `git pull` does not update it, run the install again. It needs Go, git and [zenity](https://help.gnome.org/users/zenity/stable/) (for the windows, on your graphical session).

From a clone of `heysusan/harnessctl`, or from the `harnessctl/` folder of `heysusan/susan-dev`:

```
make install
```

The target runs `go vet` and `go test`, builds into a temporary file of the destination folder, then tries that file as a guard: a `Read` of `go.mod` in the folder must pass, and a `Read` of `$HOME/.harnessctl-trial` must receive `deny`. When the trial fails, it prints `make: the built harnessctl failed the trial run; the installed one is unchanged.`, removes the temporary file and exits with a non-zero code. Otherwise it keeps the replaced binary or link as `.harnessctl.previous` when it differs, renames the new file over `harnessctl` in a single step, and prints `harnessctl <version> installed to <path>`. `PREFIX` chooses another folder than `~/.local/bin`; that folder must be in the `PATH` of your Claude Code sessions, because the hook calls `harnessctl` by its bare name.

Then register the account guard:

```
harnessctl hook install sandbox
```

On the administration workstation of the [homelab setup](../../setups/homelab/), `make -C nexus/infra install` installs `harnessctl` with the nexus commands. Run it from the main checkout of `heysusan/susan-dev` (the clone that is not a worktree), on the `main` branch with no uncommitted change: otherwise the target stops before building anything, with a message that names the failed check and the command to run. In order, it registers the nexus guard as `nexusadm hook nexus` in the `.claude/settings.json` of the project, installs `harnessctl` with `make install` of `harnessctl/`, then runs `harnessctl hook install sandbox`. Before you run it, close the Claude Code sessions of that project: a session reads its hooks when it starts.

`make -C nexus/infra uninstall` removes the nexus commands and the nexus guard. It keeps `harnessctl` and the account guard: a registered hook whose command is missing blocks every tool call. To remove them, run `harnessctl hook install sandbox --remove`, then delete `~/.local/bin/harnessctl`.

### Roll back

If an installed `harnessctl` blocks your sessions, restore the previous one from a terminal, without `harnessctl`:

```
mv -fT ~/.local/bin/.harnessctl.previous ~/.local/bin/harnessctl
```

Replace `~/.local/bin` with your `PREFIX` if you set one. On the homelab workstation, the first install of the published binary also keeps the project settings from before the install; to return to the former nexus guard, run from the root of the main checkout:

```
cp .claude/settings.json.before-harnessctl-switch .claude/settings.json
```

Claude Code reads its hooks when a session starts: open a new session after the rollback.

## Synopsis

```
harnessctl edit <path> --old <text> --new <text> [--replace-all] [--reason <text>]
harnessctl hook sandbox
harnessctl hook install sandbox [--remove]
harnessctl allow <folder> --reason <text> [--days 1..30] [--project <name>]
harnessctl revoke <folder>
harnessctl list [--json]
harnessctl import
harnessctl report [--days N]
harnessctl version
```

Without arguments, or with an unknown subcommand, `harnessctl` prints this usage on standard error and exits with code 2.

## Confirmation window

`edit`, `allow`, `import` and `hook install` show what they are about to do in a window with two buttons, `Allow` and `Refuse`. Only a click on `Allow` lets the command write. Clicking `Refuse` or closing the window exits with code 3. When zenity is missing, no display is reachable, or five minutes pass without an answer, nothing is written: `edit` and `hook install` exit with code 4, `allow` and `import` with code 1. The requests and decisions of `hook install` go to the window journal (see the last section).

## edit

```
harnessctl edit <path> --old <text> --new <text> [--replace-all] [--reason <text>]
```

Replaces text in a harness file, the same way as the Edit tool of Claude Code, after confirmation.

| Option | Description |
|---|---|
| `--old <text>` | Text to replace. It must appear exactly once, unless `--replace-all` is given. An empty value on a missing file creates the file with the `--new` text. |
| `--new <text>` | Replacement text. It must differ from `--old`. |
| `--replace-all` | Replaces every occurrence. |
| `--reason <text>` | Reason shown in the window. |

A value that starts with `@` is read from a file of the project: `--new @draft.md` reads `draft.md`. A file outside the project exits with code 1. Start the value with `@@` to pass a text that begins with a single `@`.

The window shows the file, the working folder, the number of occurrences, the removed lines (prefixed with `-`) and the added lines (prefixed with `+`). The reason comes last, under `Reason given by the agent, not checked:`, each of its lines prefixed with `|`: `harnessctl` checks the other facts against the file, not the reason. After you allow it, `harnessctl` reads the file again: if the file changed in the meantime, nothing is written and the command exits with code 1. The write goes through a temporary file and a rename, and keeps the file mode.

The path resolves from the current folder, against the project roots: `CLAUDE_PROJECT_DIR`, the top of the working tree of the current folder (`git rev-parse --show-toplevel`) and the main repository of that folder, or the current folder outside a repository. In a worktree, `harnessctl edit CLAUDE.md …` changes the `CLAUDE.md` of that worktree. A path outside the harness exits with code 1 and opens no window: edit it directly.

```
harnessctl edit CLAUDE.md --old "Node 20" --new "Node 22" --reason "Runtime upgrade"
```

## Harness lists

The harness is the union of two lists in the same format.

The built-in list, `harness.txt`, is embedded in the binary:

| Path | Content |
|---|---|
| `~/.claude/rules/`, `~/.claude/skills/`, `~/.claude/hooks/`, `~/.claude/commands/` | Folders, with all they contain. |
| `~/.claude/CLAUDE.md`, `~/.claude/settings.json`, `~/.claude/settings.local.json` | Account-wide instructions and settings. |
| `CLAUDE.md` | Instructions, at the root of the project. |
| `.claude/` | Folder at the root of the project, with all it contains. |
| `**/AGENTS.md` | Instructions for the agents, in any folder of the project. |

The project list, `<root>/.claude/harness.txt`, is read for each project root when it exists. It is under `.claude/`, so in the built-in list: you change it with `harnessctl edit`. The one of `heysusan/susan-dev` holds `openspec/config.yaml`, `.agents/`, `.vibe/` and `susan/internal/costs/infrastructure/prices/prices.json` (the price table of the models, from which costs are computed).

Format:

- one entry per line; `#` starts a comment;
- `~/` is the home folder, any other entry is relative to the project root;
- a trailing `/` is a folder and everything in it; without it, a file;
- `**/NAME` is a file of that name in any folder under the root.

An entry of the project list that starts with `~/` or `/`, or that contains `..`, is ignored: a project protects its own files only. An unreadable project list makes `edit` exit with code 1, and the account guard returns `deny` for the call, with a message that names the file. Symbolic links are followed before the check.

## hook sandbox

```
harnessctl hook sandbox
```

Account guard: it keeps tool calls inside the project folder and protects the harness. Claude Code runs it before `Bash`, `Read`, `Write`, `Edit`, `MultiEdit`, `NotebookEdit`, `Glob`, `Grep`, `EnterWorktree`, `Agent` and `Task`. The command reads the tool call as JSON on standard input.

A path is allowed when it falls in one of these places:

- the project roots (see `edit`), worktrees included;
- `~/.claude/`;
- `/tmp/claude-*`;
- a folder of the exceptions registry whose grant has not expired;
- anywhere outside your home folder and outside `/mnt`, `/media`, `/srv`, `/opt`, `/data` and the home folder of root. System paths such as `/usr`, `/etc` or `/tmp` are not guarded.

For file tools, the guard checks the `file_path`, `path`, `notebook_path` and `directory` fields. For `Bash`, it reads the text of the command: absolute paths, paths starting with `~`, `$HOME` or `${HOME}`, relative paths that climb with `..` (`../x`, `./../x`), and the targets of `cd` and `pushd`, relative ones included. A relative path is resolved from the working folder of the call, not from a `cd` earlier in the same command. A guarded path quoted in a string or a comment is blocked too. In the body of a heredoc (`<<'EOF'` ... `EOF`), relative paths are not read: that body is usually program text, whose `../` imports and links are not paths of the shell. Absolute paths and paths starting with `~` are read there as everywhere else.

The guard also blocks:

- the creation of a worktree under `.claude/worktrees/`: `EnterWorktree` with a `name` or without a `path`, a sub-agent with `isolation: "worktree"`, and a `git worktree add` command that targets `.claude/worktrees`. Worktrees go under `<project>/.worktrees/<name>`;
- writes to a harness file: `Write`, `Edit`, `MultiEdit` and `NotebookEdit`, and `Bash` commands that write there (redirection, `tee`, `mv`, `cp`, `rm`, `sed -i` and similar). The message points to `harnessctl edit`. The arguments of `harnessctl` itself do not count as a write;
- for the reading sub-agents of Claude Code (`agent_type` `Explore`, `Plan` or `claude-code-guide`), which have Bash but neither Write nor Edit, the Bash commands that write: an output redirection to a file other than `/dev/null` or a standard stream, `tee`, `mv`, `rm`, `cp`, `touch` and the other programs that write their arguments, `sed -i` and `perl -i`, and the git subcommands that change the working tree, the index, the history or a remote (`commit`, `checkout`, `reset`, `stash`, `push`…). `git worktree list`, `git stash list` and `git stash show` pass. The same check applies inside `bash -c`, `eval`, `$(...)` and backquotes. A script that writes by itself (`python3 -c`, a heredoc) is not seen.

Each block, and each use of an exception, adds a line to the audit log, `sandbox-audit.log` next to the exceptions registry (mode 600): date, kind (`DENIED`, `DENIED-WORKTREE`, `DENIED-READONLY` or `exception-used`), working folder, tool, path and details. The former `~/.claude/sandbox-audit.log` is no longer written and stays as the archive.

The guard exits with code 0. When the call is allowed, it prints nothing. When it is blocked, it prints the `PreToolUse` decision of Claude Code on standard output, with the reason:

```json
{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"..."}}
```

Input that is not valid JSON produces no decision.

## hook install

```
harnessctl hook install sandbox [--remove]
```

Registers the account guard in `~/.claude/settings.json`, or removes it with `--remove`, after confirmation. The entry carries the matcher `Bash|Read|Write|Edit|MultiEdit|NotebookEdit|Glob|Grep|EnterWorktree|Agent|Task` and runs `harnessctl hook sandbox || exit 2` with a 10-second timeout: when the guard is missing or crashes, Claude Code blocks the call. Registration replaces earlier registrations of the same guard, including the former Python guards, and keeps the order of the other keys. When the guard is already registered as expected, or absent for `--remove`, the command prints `unchanged` and exits with code 0 without opening a window. Before the first change, the original file is saved next to it with the suffix `.avant-harnessctl`. A settings file that is not a JSON object exits with code 1 and nothing is written. `harnessctl hook install nexus` exits with code 2 and the usage: the nexus guard registers through `nexusadm` (next section).

```
harnessctl hook install sandbox
```

## Nexus guard of the homelab setup

The guard that keeps cluster commands on `nexusctl`, `nexushelm` and `nexusadm` is not in `harnessctl`: it is `nexusadm hook nexus`, registered in the `.claude/settings.json` of the `heysusan/susan-dev` project by `nexusadm hook install nexus [--remove]`, with the command `nexusadm hook nexus || exit 2`. This registration removes the former `harnessctl hook nexus` line. Claude Code runs it before `Bash`, `Read`, `Write`, `Edit`, `MultiEdit`, `NotebookEdit`, `Glob` and `Grep`. It blocks:

- the programs `kubectl`, `helm`, `secret-tool` and the internal binary of `nexusctl`, in command position, also behind `sudo`, `env`, `xargs`, `bash -c`, `eval`, `ssh`, `$(...)` and backquotes;
- `microk8s kubectl`, `microk8s helm`, `microk8s config`, `microk8s ctr`, and `kubectl`, `helm` or `microk8s` started by `snap run`;
- any text that names the `.kube` folder, the administration kubeconfig, the access configuration folder of nexus, the token socket or port 16443 of the Kubernetes API, in a command or in the path of a file tool.

Each block adds a line to `nexus/infra/.nexusctl/guard.log` of the project when that folder exists. The guard reads the text of commands: a path built at run time, a script written then started, or another scripting language gets past it.

## allow

```
harnessctl allow <folder> --reason <text> [--days 1..30] [--project <name>]
```

Opens a folder outside the project to the agent, after confirmation.

| Option | Description |
|---|---|
| `--reason <text>` | Required. Reason shown in the window and stored in the registry. |
| `--days N` | Validity, from 1 to 30 days. Default: 30. The grant ends on today's date plus `N` days. |
| `--project <name>` | Project name stored in the registry. |

The folder must exist. The command exits with code 1 for your home folder or one of its parents, for a folder of secrets or a folder that contains one (`.kube`, `.ssh`, `.gnupg`, `.config/nexus`, `.config/harnessctl`, `.local/share/keyrings`, `.claude` in your home), and for a folder already inside the project. When an exception covers the same folder, the window says so and the grant renews it. After you allow it, the command adds a grant to the registry and prints the expiry date.

```
harnessctl allow ../shared-fixtures --reason "Read the shared test fixtures" --days 7
```

## revoke

```
harnessctl revoke <folder>
```

Closes an open folder: it adds a revocation to the registry. It removes a right, so it opens no window. A folder with no exception in force exits with code 1.

## list

```
harnessctl list [--json]
```

Prints the exceptions in force, sorted by folder: one line per folder with the folder, the expiry date, the project and the reason, separated by tabs. Without any exception, the output is `No exception in force.` With `--json`, each exception is a JSON object on its own line, and no exception prints nothing.

## report

```
harnessctl report [--days N]
```

Prints the decisions taken in the confirmation windows of `harnessctl` over the last `N` days (default 30, from 1 to 3650), read from the window journal. One line per tool and command, with the columns `TOOL`, `COMMAND`, `GRANTED` (windows allowed), `REFUSED` (denied), `UNANSWERED` (window not shown or delay elapsed) and `ACCEPTED` (share allowed among the windows answered). Unreadable journal lines are skipped and counted on the last line. A missing journal exits with code 1. The windows of `nexusctl` and `nexusadm`, and those of `harnessctl` before the published binary, show in `nexusadm log`.

```
harnessctl report --days 7
```

## import

```
harnessctl import
```

Copies the former registry into an empty registry, after confirmation. It reads two legacy files of `~/.claude/`: `sandbox-exceptions.md`, whose lines become archive entries that grant nothing, and `sandbox-allow.txt`, whose lines `YYYY-MM-DD /path` that have not expired become grants. The command exits with code 1 when neither file exists or when the registry already holds events.

## version

```
harnessctl version
```

Prints the version set at build time by `make install` (`git describe`), or `dev` for a plain `go build`.

## Exceptions registry

The registry is `harnessctl/exceptions.jsonl` in your user configuration directory (`$XDG_CONFIG_HOME`, by default `~/.config`). It holds one JSON object per event: `octroi` (grant), `revocation` or `archive`, with the date, the project, the folder, the reason, who granted it and the expiry date (`YYYY-MM-DD`). The keys and values stay in French, compatible with registries written before the published version. The state of a folder is its last event. A grant applies until the end of its expiry date; after that, it opens nothing until you grant it again. The file is created in mode 600 in a folder in mode 700. The account guard reads it on each call; a registry that cannot be read opens nothing.

The registry is under `~/.config`, which the account guard keeps out of reach of the agent: only `harnessctl`, after your confirmation, writes there.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Success, or nothing to change. The `hook sandbox` guard always exits with 0. |
| 1 | Failure: path outside the harness, text not found or ambiguous, file changed during the confirmation, folder that cannot be opened, registry or journal that cannot be read or written, window unavailable for `allow` and `import`. |
| 2 | Wrong usage. |
| 3 | You clicked `Refuse` or closed the window. |
| 4 | The window of `edit` or `hook install` could not open or got no answer within five minutes. |

## Files and environment variables

The paths do not depend on where the binary is installed.

| Name | Role |
|---|---|
| `$XDG_CONFIG_HOME/harnessctl/exceptions.jsonl` | Exceptions registry. By default under `~/.config`. |
| `HARNESSCTL_REGISTRY` | Path of the registry, instead of the default one. Its folder also holds `sandbox-audit.log` and, without `HARNESSCTL_JOURNAL`, `journal.jsonl`. The former `HARNESSCTL_REGISTRE` variable is no longer read. |
| `sandbox-audit.log`, in the registry folder | Audit log of the account guard. |
| `journal.jsonl`, in the registry folder | Window journal: sessions and decisions, read by `report`. |
| `HARNESSCTL_JOURNAL` | Path of the window journal, instead of the default one. |
| `CLAUDE_PROJECT_DIR` | First project root, set by Claude Code for hooks. |
| `<root>/.claude/harness.txt` | Harness list of the project. |
| `~/.claude/settings.json` | Settings where `hook install` registers the account guard. |
| `~/.local/bin/.harnessctl.previous` | Binary or link replaced by the last install, for the rollback. |
