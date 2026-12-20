# lazyspice

A terminal UI for [git-spice](https://abhinav.github.io/git-spice/), meant to sit next to lazygit: lazygit for worktrees, diffs and staging, lazyspice for the stack inside a worktree.

It shows your stacks, suggests the next step, and runs git-spice commands from the keyboard. It never reimplements a command: the real one takes over the terminal, so git-spice's own prompts, editors and conflict messages work as usual.

## Install

Needs `git` and `git-spice` on your `PATH`, and Go 1.27 to build.

With [mise](https://mise.jdx.dev/), from this folder:

```sh
mise trust && mise install   # once: installs the Go version pinned in mise.toml
mise run install             # builds ~/.local/bin/lazyspice
```

Without mise:

```sh
go build -o ~/.local/bin/lazyspice .
```

Make sure `~/.local/bin` is on your `PATH`. Run `mise run install` again after pulling changes.

### The single-key workflow needs your mise tasks

The single keys `i` `t` `n` `p` `y` `Y` run global mise tasks rather than git-spice directly, so the mise file stays the one place that defines your workflow:

| Key | Runs | Purpose |
|---|---|---|
| `i` | `mise run --global stack:setup` | set up git-spice and GitHub auth |
| `t` | `mise run --global stack:start` | track this branch as the first PR |
| `n` | `mise run --global stack:next <name>` | next PR: new branch above this one (asks for the name) |
| `p` | `mise run --global stack:submit` | restack, then submit the stack |
| `y` | `mise run --global stack:sync` | sync after a merge on GitHub |
| `Y` | `mise run --global stack:sync-and-submit` | sync, then submit what is left |

If a task is missing or renamed, that key fails with mise's error; everything else keeps working.

## Use

Run `lazyspice` inside a repository or worktree.

- **Stacks** (left): every tracked branch, tops of stacks first and trunk last. `■` is the checked-out branch. Rows show `needs restack`, the PR and its status, `not submitted`, unpushed commits (`↑2 ↓0`) and, on the right, `⌂ name` for a branch checked out in a worktree (`⌂ here` for this one). The pane's title names the worktree you are in. Each branch lists its own commits below it, newest first. Colors follow your terminal theme: the checked-out branch is cyan and its stack bold, other stacks are dimmed; PRs are green when open, magenta when merged, red when closed; yellow marks what needs attention and red what is broken.
- **Next** (top right): suggestions for the checked-out stack, each with the key to press.
- **Keys** (bottom right): what you can press now, with the exact command it runs.

After a command finishes, its output stays on screen until you press enter. The view refreshes after every command and when the terminal regains focus; `ctrl+r` refreshes by hand (needed in tmux unless `focus-events` is on).

### Keys

| Key | Action |
|---|---|
| `j` / `k` (or arrows) | move the cursor |
| `⏎` | check out the selected branch, or go to the worktree that has it |
| `u⏎` `d⏎` `U` `D` | check out the branch above, below, top, bottom |
| `esc` | cancel a half-typed shorthand |
| `ctrl+r` | refresh |
| `q` | quit |

### Worktrees

git-spice's stacks belong to the repository, so every worktree shows all of them; the `⌂` markers say where each branch is checked out. Git will not check out a branch that another worktree holds, so `⏎` on such a branch moves lazyspice into that worktree instead: the title changes and every command now runs there. Your shell stays where it was when you quit.

A worktree on a branch git-spice does not track has no row in the tree, so it cannot be reached this way.

### Publishing

`p` restacks and submits the checked-out stack without leaving lazyspice: a popup shows the output as it arrives, a progress bar counting the branches restacked and submitted, and the result. `ctrl+c` cancels the command; `⏎` closes the popup once it has finished.

git-spice cannot ask questions inside the popup, and it asks for a title and description for every new PR. So when a branch of the stack has no PR yet, `p` first asks:

- `f` fills them from the commit messages (`--fill`) and stays in the popup.
- `w` hands the terminal to git-spice so you can write them, as `ss` does.

The fill option appends `--fill` to your `stack:submit` task, so that task has to end with the `git-spice stack submit` command.

### Merging

`m` merges the bottom PR of the checked-out stack, the only one git-spice can merge on its own. It asks two questions in a popup:

1. How: `s` squash, `m` merge, `r` rebase.
2. A confirmation naming the branch and PR: `y` yes, `n` no.

Press the key, or move with `j`/`k` and press `⏎`; `esc` cancels at either step. It then runs `git -c spice.experiment.merge=true spice --no-prompt branch merge --branch=<bottom> --method=<method>` in the same popup as publishing, which also restacks and resubmits the branches above. The second question replaces git-spice's own "Merge 1 change(s) bottom-up?", which it cannot ask inside the popup. git-spice waits for the PR to become mergeable (30 minutes by default); `ctrl+c` stops waiting. If the bottom branch has no PR yet, it says so and merges nothing.

### Shorthands

Everything else is git-spice's own shorthand: type `usr` and it runs `git-spice upstack restack`, the same as `gs usr` in a shell. Type the first letter to see the options:

| Type | Family |
|---|---|
| `b…` | branch: `bc` create, `bco` checkout, `bd` delete, `br` restack, `bs` submit, `bon` onto, `bfo` fold, `bsq` squash, … |
| `us…` | upstack: `uss` submit, `usr` restack, `uso` onto, `usd` delete |
| `ds…` | downstack: `dss` submit, `dsr` restack, `dse` edit, `dstr` track, `dsm` merge |
| `s…` | stack: `ss` submit, `sr` restack, `se` edit, `sd` delete, `sm` merge |
| `c…` | commit: `cc` create, `ca` amend, `csp` split, `cf` fixup, `cp` pick |
| `r…` | repo: `rs` sync, `rr` restack |
| `rb…` | rebase: `rbc` continue, `rba` abort |

A shorthand that is also the start of a longer one (`bc` and `bco`, `u` and `us…`) waits for enter. The Keys pane marks those with `⏎`.

### Acting on another branch

Move the cursor onto a branch other than the checked-out one and the shorthands that can take a branch run against it. The footer names the target, and each aimed row shows `→ branch` and the full command.

| Passed as | Shorthands |
|---|---|
| `--branch <selected>` | `bfo` `bsp` `bsq` `br` `bon` `bdi` `bs`, `uss` `usr` `uso`, `dss` `dse` `dsr`, `sr` `se` |
| `--target <selected>` | `bc` (new branch above the selected one) |
| `-- <selected>` | `bco` `buntr` `bd` |

Things to know:

- Only a cursor you moved aims. After any command it returns to the checked-out branch.
- The rest always act on the checked-out branch, whatever the cursor says: the single-key workflow, `ss`, `sd`, `usd`, `be`, `brn`, the merges and the commit commands. Those rows show no `→`.
- git-spice may still move your checkout: restacking another branch leaves you on it when it actually rebases.
- Suggestions describe the checked-out stack, not the selected one.

## Develop

```sh
go test ./...
```

The whole program is `main.go`; the keymap is the `actions` table in it.
