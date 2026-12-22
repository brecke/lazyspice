# lazyspice

A terminal UI for [git-spice](https://abhinav.github.io/git-spice/), meant to sit next to lazygit: lazygit for worktrees, diffs and staging, lazyspice for the stack inside a worktree.

It shows your stacks, suggests the next step, and runs git-spice commands from the keyboard. It never reimplements a command: it runs the real one, in a popup when the command has nothing to ask and on the terminal otherwise, so git-spice's own prompts and editors work as usual.

![lazyspice in a terminal: the stacks as a tree with their commits and pull requests on the left, suggested next steps and the keys on the right](docs/screenshot.png)

## Install

The only thing lazyspice needs at run time is [git-spice](https://abhinav.github.io/git-spice/start/install/), on your `PATH` under the name `git-spice`, next to `git`. Building it takes Go 1.27 or newer.

With [Homebrew](https://brew.sh/), on macOS or Linux:

```sh
brew install brecke/tap/lazyspice
```

With Go:

```sh
go install github.com/brecke/lazyspice@latest
```

That puts `lazyspice` in `$(go env GOPATH)/bin`; make sure that folder is on your `PATH`. Run the same command again to update.

Or download a prebuilt binary for macOS or Linux from the [releases page](https://github.com/brecke/lazyspice/releases), unpack it and put `lazyspice` on your `PATH`.

Or, from a clone:

```sh
go build -o ~/.local/bin/lazyspice .
```

The clone carries a `mise.toml` that pins the Go version for working on lazyspice: with [mise](https://mise.jdx.dev/), `mise install` fetches it and `mise run install` does the build above. lazyspice itself never calls mise.

## Use

Run `lazyspice` inside a repository or worktree. `lazyspice --version` prints the version.

- **Stacks** (left): every tracked branch drawn as a tree, tops of stacks first and trunk last, with lines showing what sits on what. `◉` is the checked-out branch, `●` a branch with a PR (in the PR's color) and `○` one without. A dashed yellow link (`╭╌`) means the branch needs restacking onto its base. Rows show `needs restack`, the PR and its status, `not submitted`, unpushed commits (`↑2 ↓0`) and, on the right, `⌂ name` for a branch checked out in a worktree (`⌂ here` for this one). The pane's title names the worktree you are in. Each branch lists its own commits below it, newest first. Colors follow your terminal theme: the checked-out branch is cyan and its stack bold, other stacks are dimmed; PRs are green when open, magenta when merged, red when closed; yellow marks what needs attention and red what is broken.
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

### Workflow keys

The everyday path through a stack, one key each:

| Key | Runs | Purpose |
|---|---|---|
| `i` | `git-spice repo init`, then `git-spice auth login` if you are not signed in | set up git-spice in this repository |
| `t` | `git-spice branch track` | track a branch made outside git-spice; its base is guessed |
| `n` | `git-spice branch create --no-commit <name>` | next PR: new branch above this one (asks for the name) |
| `p` | `git-spice stack restack && git-spice stack submit` | publish the stack, see [Publishing](#publishing) |
| `y` | `git-spice repo sync --restack` | after a merge: update trunk, drop merged branches, restack |
| `Y` | the same sync, then restack and submit | sync, then publish what is left of the stack |
| `m` | `git-spice branch merge` | merge the bottom PR, see [Merging](#merging) |

`Y` remembers the top of the stack first, because the sync can delete the branch you are on, and returns to it before submitting. `p`, `y` and `Y` run in a popup, where git-spice cannot ask questions. During a sync it would ask whether to delete a branch whose PR was closed without merging, or was merged while the branch has other commits; in the popup it warns and keeps the branch. Delete it with `bd` if you want it gone.

### Worktrees

git-spice's stacks belong to the repository, so every worktree shows all of them; the `⌂` markers say where each branch is checked out. Git will not check out a branch that another worktree holds, so `⏎` on such a branch moves lazyspice into that worktree instead: the title changes and every command now runs there. Your shell stays where it was when you quit.

A worktree on a branch git-spice does not track has no row in the tree, so it cannot be reached this way.

### Publishing

`p` restacks and submits the checked-out stack without leaving lazyspice: a popup shows the output as it arrives, a progress bar counting the branches restacked and submitted, and the result. `ctrl+c` cancels the command; `⏎` closes the popup once it has finished.

git-spice cannot ask questions inside the popup, and it asks for a title and description for every new PR. So when a branch of the stack has no PR yet, `p` first asks:

- `f` fills them from the commit messages (`--fill`) and stays in the popup.
- `w` hands the terminal to git-spice so you can write them, as `ss` does.

### Merging

`m` merges the bottom PR of the checked-out stack, the only one git-spice can merge on its own. It asks two questions in a popup:

1. How: `s` squash, `m` merge, `r` rebase.
2. A confirmation naming the branch and PR: `y` yes, `n` no.

Press the key, or move with `j`/`k` and press `⏎`; `esc` cancels at either step. It then runs `git -c spice.experiment.merge=true spice --no-prompt branch merge --branch=<bottom> --method=<method>` in the same popup as publishing, which also restacks and resubmits the branches above. The second question replaces git-spice's own "Merge 1 change(s) bottom-up?", which it cannot ask inside the popup. git-spice waits for the PR to become mergeable (30 minutes by default); `ctrl+c` stops waiting. If the bottom branch has no PR yet, it says so and merges nothing.

When the merge succeeds, the popup offers `Y` next to `⏎`: sync, then submit what is left of the stack, which is what usually comes next.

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

The restacks (`rr`, `sr`, `br`, `usr`, `dsr`) ask nothing, so they run in the popup like `p` does. When one succeeds, the popup offers `p` next to `⏎`, to publish the restacked stack. A conflict shows in the popup and leaves the rebase paused: resolve and stage it, then `rbc` to continue or `rba` to abort.

`rbc`, `rba` and `rs` run in the popup too. `rbc` passes `--no-edit`, because git cannot open an editor there: the commit keeps its message. `rs` is the sync of `y` without the restack, and keeps branches the same way.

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

Every push and pull request runs `gofmt`, `go vet`, staticcheck, govulncheck and the tests (`.github/workflows/ci.yml`).

### Releasing

Pick the version, then tag an up-to-date `main` and push the tag:

```sh
git tag -a v0.2.0 -m "lazyspice v0.2.0" && git push origin v0.2.0
```

`.github/workflows/release.yml` builds the binaries, publishes the release with them, and points the Homebrew formula in [brecke/homebrew-tap](https://github.com/brecke/homebrew-tap) at the new version. It pushes there with the deploy key stored in the `TAP_DEPLOY_KEY` secret.

Dependabot opens a pull request each week for outdated Go modules and GitHub Actions (`.github/dependabot.yml`).
