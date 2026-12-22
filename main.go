// lazyspice is a keyboard front-end for git-spice. It never reimplements a
// command: an action runs the real one, in a popup when it has nothing to ask
// and on the terminal otherwise, so git-spice's own prompts and editors keep
// working.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// branch is one object of `git-spice log long --json`.
type branch struct {
	Name    string
	Current bool
	Down    *struct {
		Name         string
		NeedsRestack bool
	}
	Ups     []struct{ Name string }
	Commits []struct{ SHA, Subject string }
	Change  *struct{ ID, Status string }
	Push    *struct {
		Ahead, Behind int
		NeedsPush     bool
	}

	depth    int    // distance from trunk
	inStack  bool   // above or below the checked-out branch
	worktree string // path of the worktree it is checked out in, if any
}

type state struct {
	loaded, inited, rebasing, dirty, remote bool
	head                                    string   // checked-out branch, "" when detached
	here                                    string   // root of this worktree
	err                                     string   // git-spice failed to list branches
	branches                                []branch // tops of stacks first, trunk last
}

func out(name string, args ...string) (string, error) {
	b, err := exec.Command(name, args...).Output()
	var ee *exec.ExitError
	if errors.As(err, &ee) && len(ee.Stderr) > 0 {
		err = errors.New(strings.TrimSpace(string(ee.Stderr)))
	}
	return strings.TrimSpace(string(b)), err
}

func load() tea.Msg {
	s := state{loaded: true}
	s.head, _ = out("git", "branch", "--show-current")
	changes, _ := out("git", "status", "--porcelain")
	s.dirty = changes != ""
	remotes, _ := out("git", "remote")
	s.remote = remotes != ""
	s.here, _ = out("git", "rev-parse", "--show-toplevel")
	dirs, _ := out("git", "rev-parse", "--git-path", "rebase-merge", "--git-path", "rebase-apply")
	for _, d := range strings.Split(dirs, "\n") {
		if _, err := os.Stat(d); err == nil {
			s.rebasing = true
		}
	}
	// Check first: `git-spice log` silently initializes an uninitialized repo.
	if _, err := out("git", "show-ref", "--verify", "--quiet", "refs/spice/data"); err != nil {
		return s
	}
	s.inited = true
	raw, err := out("git-spice", "--no-prompt", "log", "long", "--all", "--cr-status", "--json")
	if err == nil {
		s.branches, err = tree(raw)
	}
	if err != nil {
		s.err = err.Error()
	}
	// From git, not git-spice's JSON: that leaves out trunk and the checked-out branch.
	worktrees, _ := out("git", "worktree", "list", "--porcelain")
	where := places(worktrees)
	for i := range s.branches {
		s.branches[i].worktree = where[s.branches[i].Name]
	}
	return s
}

// places maps every checked-out branch to the path of its worktree, from
// `git worktree list --porcelain`.
func places(porcelain string) map[string]string {
	where, path := map[string]string{}, ""
	for _, l := range strings.Split(porcelain, "\n") {
		if p, ok := strings.CutPrefix(l, "worktree "); ok {
			path = p
		}
		if b, ok := strings.CutPrefix(l, "branch refs/heads/"); ok {
			where[b] = path
		}
	}
	return where
}

// tree orders git-spice's unordered JSON stream the way `git-spice log` draws
// it: every branch above the branch it is stacked on, trunk last.
func tree(raw string) ([]branch, error) {
	byName := map[string]*branch{}
	var trunks []*branch
	var cur *branch
	for dec := json.NewDecoder(strings.NewReader(raw)); dec.More(); {
		b := new(branch)
		if err := dec.Decode(b); err != nil {
			return nil, err
		}
		byName[b.Name] = b
		if b.Down == nil {
			trunks = append(trunks, b)
		}
		if b.Current {
			cur = b
		}
	}
	below := map[string]bool{} // the checked-out branch and everything under it, except trunk
	for b := cur; b != nil && b.Down != nil; b = byName[b.Down.Name] {
		below[b.Name] = true
	}
	var ordered []branch
	var walk func(b *branch, depth int, above bool)
	walk = func(b *branch, depth int, above bool) {
		b.depth, b.inStack = depth, above || b.Current || below[b.Name]
		for _, up := range b.Ups {
			if u := byName[up.Name]; u != nil {
				walk(u, depth+1, above || b.Current)
			}
		}
		ordered = append(ordered, *b)
	}
	for _, t := range trunks {
		walk(t, 0, false)
	}
	return ordered, nil
}

type hint struct{ keys, text string }

// suggest proposes the next actions for the current repository state.
func suggest(s state) []hint {
	switch {
	case !s.loaded:
		return nil
	case s.rebasing:
		return []hint{
			{"rbc", "rebase paused: resolve and stage the conflicts, then continue"},
			{"rba", "or abort the rebase"},
		}
	case !s.inited && !s.remote:
		// Setup signs in against the remote and fails without one.
		return []hint{{"", "no git remote yet: add one before setting up git-spice"}}
	case !s.inited:
		return []hint{{"i", "git-spice is not set up in this repository"}}
	}
	var hs []hint
	var merged, restack, submit []string
	tracked, onTrunk, sync := false, false, "y"
	for _, b := range s.branches {
		if b.Current {
			tracked, onTrunk = true, b.Down == nil
		}
		if b.Change != nil && b.Change.Status == "merged" {
			merged = append(merged, b.Change.ID)
			if b.inStack {
				sync = "Y" // this stack lost a branch: publish what is left too
			}
			continue
		}
		if !b.inStack || b.Down == nil {
			continue
		}
		if b.Down.NeedsRestack {
			restack = append(restack, b.Name)
		}
		if len(b.Commits) > 0 && (b.Change == nil || b.Push != nil && b.Push.NeedsPush) {
			submit = append(submit, b.Name)
		}
	}
	if len(merged) > 0 {
		hs = append(hs, hint{sync, strings.Join(merged, ", ") + " merged: sync trunk and drop merged branches"})
	}
	if !tracked && s.head != "" {
		hs = append(hs, hint{"t", s.head + " is not tracked: track it to make it part of a stack"})
	}
	if len(restack) > 0 {
		hs = append(hs, hint{"sr", "needs restack: " + strings.Join(restack, ", ")})
	}
	switch {
	case len(submit) > 0 && s.remote:
		hs = append(hs, hint{"p", "unpublished commits: " + strings.Join(submit, ", ")})
	case len(submit) > 0:
		hs = append(hs, hint{"", "unpublished commits, but no git remote to submit to: " + strings.Join(submit, ", ")})
	}
	switch {
	case s.dirty && onTrunk:
		hs = append(hs, hint{"n", "uncommitted changes on trunk: start a branch for them"})
	case s.dirty && tracked:
		hs = append(hs, hint{"cc", "commit staged changes (ca amends); branches above restack automatically"})
	case len(hs) == 0 && tracked:
		hs = append(hs, hint{"n", "all in sync: start the next PR above " + s.head})
	}
	return hs
}

// action.target is how the command takes a branch other than the checked-out
// one: a flag, or "--" for a positional argument. Empty when it cannot.
type action struct{ keys, sh, desc, target string }

// actions is the whole keymap. Single keys are the everyday workflow; the rest
// are git-spice's own shorthands, so what you type here also works as `gs <keys>`.
var actions = []action{
	{"i", `{ git show-ref --verify --quiet refs/spice/data || git-spice repo init; } && { git-spice auth status || git-spice auth login; }`, "set up git-spice here and sign in", ""},
	{"t", "git-spice branch track", "track this branch; git-spice guesses its base", ""},
	{"n", `printf 'New branch name: '; read -r name && [ -n "$name" ] && git-spice branch create --no-commit -- "$name"`, "next PR: new branch above this one", ""},
	// Whatever asks nothing runs in a popup (start); p and Y from here instead when git-spice has to prompt (askSubmit).
	{"p", "git-spice stack restack && git-spice stack submit", "publish: restack, then submit the stack", ""},
	{"y", "git-spice repo sync --restack", "sync after a merge: update trunk, drop merged branches", ""},
	// Sync can delete the checked-out branch: remember the top of the stack and return to it before submitting.
	{"Y", `git-spice bottom --dry-run >/dev/null && top=$(git-spice top --dry-run) && git-spice repo sync --restack && { git show-ref --verify --quiet "refs/heads/$top" || { echo "No branches left in this stack."; exit 0; }; } && { git-spice bottom --dry-run >/dev/null 2>&1 || git-spice branch checkout "$top"; } && git-spice stack restack && git-spice stack submit`, "sync, then submit what is left", ""},
	// m opens the merge menus (askMerge); the command is shown, never run from here.
	{"m", "git-spice branch merge", "merge the bottom PR: pick how, then confirm", ""},
	{"u", "git-spice up", "check out the branch above", ""},
	{"d", "git-spice down", "check out the branch below", ""},
	{"U", "git-spice top", "check out the top of the stack", ""},
	{"D", "git-spice bottom", "check out the bottom of the stack", ""},

	{"bc", "git-spice branch create", "commit staged changes to a new branch", "--target"},
	{"bco", "git-spice branch checkout", "pick a branch to check out", "--"},
	{"btr", "git-spice branch track", "track a branch", ""},
	{"buntr", "git-spice branch untrack", "forget a tracked branch", "--"},
	{"bd", "git-spice branch delete", "delete branches", "--"},
	{"bfo", "git-spice branch fold", "merge a branch into its base", "--branch"},
	{"bsp", "git-spice branch split", "split a branch on commits", "--branch"},
	{"bsq", "git-spice branch squash", "squash a branch into one commit", "--branch"},
	{"be", "git-spice branch edit", "edit the commits in a branch", ""},
	// Not aimed: git-spice reads a single argument as the new name of the checked-out branch.
	{"brn", "git-spice branch rename", "rename a branch", ""},
	{"br", "git-spice branch restack", "restack this branch only", "--branch"},
	{"bon", "git-spice branch onto", "move only this branch onto another", "--branch"},
	{"bdi", "git-spice branch diff", "diff a branch against its base", "--branch"},
	// The merges stay on the checked-out branch: their --branch splits names on commas.
	{"bm", "git-spice branch merge", "merge a branch into trunk", ""},
	{"bs", "git-spice branch submit", "submit this branch only", "--branch"},

	{"uss", "git-spice upstack submit", "submit this branch and those above", "--branch"},
	{"usr", "git-spice upstack restack", "restack this branch and those above", "--branch"},
	{"uso", "git-spice upstack onto", "move this branch and those above onto another", "--branch"},
	{"usd", "git-spice upstack delete", "delete all branches above this one", ""},

	{"dstr", "git-spice downstack track", "track all untracked branches below", ""},
	{"dss", "git-spice downstack submit", "submit this branch and those below", "--branch"},
	{"dsm", "git-spice downstack merge", "merge this branch and those below", ""},
	{"dse", "git-spice downstack edit", "reorder the branches below", "--branch"},
	{"dsr", "git-spice downstack restack", "restack this branch and those below", "--branch"},

	{"ss", "git-spice stack submit", "submit the whole stack", ""},
	{"sm", "git-spice stack merge", "merge the whole stack", ""},
	{"sr", "git-spice stack restack", "restack the whole stack", "--branch"},
	{"se", "git-spice stack edit", "reorder the branches in the stack", "--branch"},
	{"sd", "git-spice stack delete", "delete all branches in the stack", ""},

	{"cc", "git-spice commit create", "commit staged changes, restack above", ""},
	{"ca", "git-spice commit amend", "amend the last commit, restack above", ""},
	{"csp", "git-spice commit split", "split the last commit", ""},
	{"cf", "git-spice commit fixup", "fix up a commit below", ""},
	{"cp", "git-spice commit pick", "cherry-pick a commit", ""},

	{"rs", "git-spice repo sync", "pull trunk, delete merged branches", ""},
	{"rr", "git-spice repo restack", "restack all tracked branches", ""},

	// --no-edit: it runs in the popup, where git cannot open an editor for the commit message.
	{"rbc", "git-spice rebase continue --no-edit", "continue an interrupted operation", ""},
	{"rba", "git-spice rebase abort", "abort an interrupted operation", ""},
}

func bound(keys string) *action {
	for i := range actions {
		if actions[i].keys == keys {
			return &actions[i]
		}
	}
	return nil
}

// line is the command as shown and run, aimed at sel when it can take a branch.
func (a action) line(sel string) string {
	if a.target == "" || sel == "" {
		return a.sh
	}
	return a.sh + " " + a.target + " " + sel
}

// quiet actions return to the UI without a pause when they succeed.
var quiet = map[string]bool{"u": true, "d": true, "U": true, "D": true}

func matches(prefix string) (ms []action) {
	for _, a := range actions {
		if strings.HasPrefix(a.keys, prefix) {
			ms = append(ms, a)
		}
	}
	return ms
}

// press adds a key to the typed shorthand. It returns the action to run once
// the shorthand names exactly one, else the new buffer ("" when nothing matches).
func press(typed, key string) (string, *action) {
	typed += key
	ms := matches(typed)
	switch {
	case len(ms) == 0:
		return "", nil
	case len(ms) == 1 && ms[0].keys == typed:
		return "", &ms[0]
	}
	return typed, nil
}

// wrapper echoes the command, runs it on the real terminal and keeps its
// output on screen until the user has read it.
const wrapper = `d=$1 quiet=$2; shift 2
printf '\033[1;36m$ %s\033[0m\n' "$d"
"$@"; st=$?
[ "$st" -eq 0 ] && [ -n "$quiet" ] && exit 0
c=32; [ "$st" -eq 0 ] || c=31
printf '\n\033[%sm[exit %s]\033[0m press enter to return to lazyspice ' "$c" "$st"; read -r _`

type doneMsg struct{}

// run takes argv rather than a script so branch names never reach a shell parser.
func run(display string, quiet bool, argv ...string) tea.Cmd {
	q := ""
	if quiet {
		q = "1"
	}
	c := exec.Command("sh", append([]string{"-c", wrapper, "lazyspice", display, q}, argv...)...)
	return tea.ExecProcess(c, func(error) tea.Msg { return doneMsg{} })
}

// argv is the action as a command line. Aimed at sel it is plain words, never a script.
func (a action) argv(sel string) []string {
	if a.target == "" || sel == "" {
		return []string{"sh", "-c", a.sh}
	}
	return append(strings.Fields(a.sh), a.target, sel)
}

func (a action) run(sel string) tea.Cmd {
	return run(a.line(sel), quiet[a.keys], a.argv(sel)...)
}

type choice struct{ key, label string }

// menu is a question asked in a popup; an empty title means none is open.
// Without choices it is only a message.
type menu struct {
	title   string
	choices []choice
	cursor  int
	pick    func(model, choice) (tea.Model, tea.Cmd)
}

func (m model) menuKey(k string) (tea.Model, tea.Cmd) {
	mn := m.menu
	switch k {
	case "ctrl+c":
		return m, tea.Quit
	case "j", "down":
		m.menu.cursor = max(0, min(mn.cursor+1, len(mn.choices)-1))
	case "k", "up":
		m.menu.cursor = max(0, mn.cursor-1)
	case "esc", "q":
		m.menu = menu{}
	case "enter":
		m.menu = menu{}
		if mn.cursor < len(mn.choices) {
			return mn.pick(m, mn.choices[mn.cursor])
		}
	default:
		for _, c := range mn.choices {
			if c.key == k {
				m.menu = menu{}
				return mn.pick(m, c)
			}
		}
	}
	return m, nil
}

func (mn menu) view() string {
	lines := []string{strong.Render(mn.title)}
	for i, c := range mn.choices {
		cursor := "  "
		if i == mn.cursor {
			cursor = accent.Render("❯ ")
		}
		lines = append(lines, cursor+accent.Render(c.key)+"  "+c.label)
	}
	if len(mn.choices) == 0 {
		lines = append(lines, "", accent.Render("⏎")+" press enter to continue")
	}
	return pane.BorderForeground(lipgloss.Color("6")).Render(strings.Join(lines, "\n"))
}

// bottom is the lowest branch of the checked-out stack. git-spice merges
// bottom-up, so it is the only branch that can be merged on its own.
func bottom(bs []branch) *branch {
	byName := map[string]*branch{}
	var b *branch
	for i := range bs {
		byName[bs[i].Name] = &bs[i]
		if bs[i].Current {
			b = &bs[i]
		}
	}
	for b != nil && b.Down != nil {
		down := byName[b.Down.Name]
		if down == nil || down.Down == nil {
			return b
		}
		b = down
	}
	return nil // on trunk, or on a branch git-spice does not track
}

// askMerge merges the bottom PR of the checked-out stack in two questions:
// the method, then a confirmation naming exactly the branch that is merged.
// The second stands in for git-spice's own "Merge 1 change(s) bottom-up?".
func (m model) askMerge() (tea.Model, tea.Cmd) {
	b := bottom(m.s.branches)
	switch {
	case b == nil:
		m.menu = menu{title: "Nothing to merge: check out a branch of a stack first"}
	case b.Change == nil:
		m.menu = menu{title: b.Name + " has no PR yet: submit the stack first (p)"}
	case strings.Contains(b.Name, ","):
		// --branch takes a comma-separated list: never merge more than one branch.
		m.menu = menu{title: "Cannot merge " + b.Name + ": its name contains a comma"}
	default:
		name, what := b.Name, b.Name+" "+b.Change.ID
		m.menu = menu{
			title:   "Merge " + what + " into " + b.Down.Name + ": how?",
			choices: []choice{{"s", "squash"}, {"m", "merge"}, {"r", "rebase"}},
			pick: func(m model, method choice) (tea.Model, tea.Cmd) {
				m.menu = menu{
					title:   "Merge " + what + " from the bottom of the stack with " + method.label + "?",
					choices: []choice{{"y", "yes, merge it"}, {"n", "no, cancel"}},
					pick: func(m model, c choice) (tea.Model, tea.Cmd) {
						if c.key != "y" {
							return m, nil
						}
						// The merge commands are an experiment, enabled per call.
						// --no-prompt: this menu was the confirmation, and git-spice cannot ask its own in the popup.
						merging := job{
							title: "Merging " + what,
							// What usually comes next: drop the merged branch locally and publish the rest.
							offer: choice{"Y", "sync, then submit what is left"},
							then:  func(m model) (tea.Model, tea.Cmd) { return m.askSubmit(syncing, bound("Y"), false) },
						}
						return m.startJob(merging, "git", "-c", "spice.experiment.merge=true", "spice", "--no-prompt",
							"branch", "merge", "--branch="+name, "--method="+method.label)
					},
				}
				return m, nil
			},
		}
	}
	return m, nil
}

// job is a command running inside a popup: its output is captured there
// instead of taking over the terminal, so it must not need to prompt.
type job struct {
	title        string // "" when none is open
	lines        []string
	steps, total int // progress; no bar when total is 0
	started      time.Time
	took         time.Duration
	done         bool
	err          error
	cancel       func()
	next         tea.Cmd // waits for the job's next message

	// Offered next to "continue" once the job has succeeded, if set.
	offer choice
	then  func(model) (tea.Model, tea.Cmd)
}

const syncing = "Syncing, then publishing what is left"

type (
	lineMsg string
	exitMsg struct{ err error }
	tickMsg struct{}
)

// shortcut: progress counts the line git-spice 0.33 logs per branch it
// restacks or submits; if the wording changes the bar stalls while output and
// result stay right. Upgrade when git-spice reports progress as JSON.
var step = regexp.MustCompile(`: restacked on |does not need to be restacked|^INF (Created|Updated) |^INF CR .* is up-to-date`)

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return tickMsg{} })
}

// startJob runs argv in the popup; j says what to call it and what to offer afterwards.
func (m model) startJob(j job, argv ...string) (tea.Model, tea.Cmd) {
	c := exec.Command(argv[0], argv[1:]...)
	// Its own process group: cancelling stops the whole pipeline, and nothing in it can read our keys.
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0") // git must fail, not ask for credentials behind the popup
	j.started, j.lines = time.Now(), []string{"$ " + strings.TrimPrefix(strings.Join(argv, " "), "sh -c ")}
	m.job = j
	out, err := c.StdoutPipe()
	if c.Stderr = c.Stdout; err == nil {
		err = c.Start()
	}
	if err != nil {
		m.job.done, m.job.err = true, err
		return m, nil
	}
	// Repeatable: the signal misses a process being forked at that instant, and a second ctrl+c gets it.
	m.job.cancel = func() { syscall.Kill(-c.Process.Pid, syscall.SIGTERM) }
	msgs := make(chan tea.Msg)
	go func() {
		for sc := bufio.NewScanner(out); sc.Scan(); {
			msgs <- lineMsg(sc.Text())
		}
		msgs <- exitMsg{c.Wait()}
	}()
	m.job.next = func() tea.Msg { return <-msgs }
	return m, tea.Batch(m.job.next, tick())
}

func (m model) jobKey(k string) (tea.Model, tea.Cmd) {
	switch {
	case m.job.done && m.job.err == nil && m.job.then != nil && k == m.job.offer.key:
		then := m.job.then
		m.job = job{}
		return then(m)
	case !m.job.done && k == "ctrl+c":
		m.job.cancel()
		m.job.lines = append(m.job.lines, "WRN cancelled with ctrl+c") // the exit error alone reads as a crash
	case m.job.done && k == "ctrl+c":
		return m, tea.Quit
	case m.job.done && (k == "enter" || k == "esc" || k == "q"):
		m.job = job{}
	}
	return m, nil
}

// view shows the last rows lines of output in a popup w cells wide, the same
// height from the first line of output to the last.
func (j job) view(w, rows int) string {
	status := dim.Render(time.Since(j.started).Round(time.Second).String())
	switch {
	case j.done && j.err != nil:
		status = bad.Render(fmt.Sprintf("failed after %s: %v", j.took, j.err))
	case j.done:
		status = good.Render("done in " + j.took.String())
	}
	body := []string{strong.Render(j.title) + "  " + status, "", ""}
	if j.total > 0 {
		n := min(j.steps, j.total)
		if j.done && j.err == nil {
			n = j.total
		}
		const cells = 24
		fill := n * cells / j.total
		body[1] = accent.Render(strings.Repeat("█", fill)) + dim.Render(strings.Repeat("░", cells-fill)) + fmt.Sprintf(" %d/%d steps", n, j.total)
	}
	wrap := lipgloss.NewStyle().Width(w - 4) // wrapped, not clipped: the end of an error is the part that matters
	var out []string
	for _, l := range j.lines[max(0, len(j.lines)-rows):] {
		st := lipgloss.NewStyle()
		switch {
		case strings.HasPrefix(l, "ERR"), strings.HasPrefix(l, "FTL"):
			st = bad
		case strings.HasPrefix(l, "WRN"):
			st = warn
		case strings.HasPrefix(l, "$ "): // the command itself
			st = dim
		}
		for _, part := range strings.Split(wrap.Render(l), "\n") {
			out = append(out, st.Render(part))
		}
	}
	body = append(body, out[max(0, len(out)-rows):]...)
	for len(body) < rows+3 { // keeps the hint on the last line
		body = append(body, "")
	}
	hint := dim.Render("ctrl+c to cancel")
	if j.done {
		hint = accent.Render("⏎") + " press enter to continue"
		if j.err == nil && j.then != nil {
			hint += "   " + accent.Render(j.offer.key) + " " + j.offer.label
		}
	}
	body = append(body, "", hint)
	return pane.BorderForeground(lipgloss.Color("6")).Width(w).Height(rows + 7).Render(strings.Join(body, "\n"))
}

// askSubmit runs an action that ends by submitting the checked-out stack in a
// popup. git-spice cannot prompt in there, and it prompts for the title and
// description of every new PR, so with new PRs it first asks where those
// should come from. bar shows progress, for actions that only restack and submit.
func (m model) askSubmit(title string, a *action, bar bool) (tea.Model, tea.Cmd) {
	var fresh []string
	total := 0
	for _, b := range m.s.branches {
		if !b.inStack || b.Down == nil {
			continue
		}
		if bar {
			total += 2 // restacked, then submitted
		}
		if b.Change == nil {
			fresh = append(fresh, b.Name)
		}
	}
	publish := func(m model, flags string) (tea.Model, tea.Cmd) {
		return m.startJob(job{title: title, total: total}, "sh", "-c", a.sh+flags)
	}
	if len(fresh) == 0 {
		return publish(m, "")
	}
	m.menu = menu{
		title: "No PR yet for " + strings.Join(fresh, ", ") + ": title and description?",
		choices: []choice{
			{"f", "fill them from the commit messages"},
			{"w", "write them in git-spice (leaves lazyspice)"},
		},
		pick: func(m model, c choice) (tea.Model, tea.Cmd) {
			if c.key == "w" {
				return m, a.run("")
			}
			return publish(m, " --fill") // lands on the submit, the action's last command
		},
	}
	return m, nil
}

// start runs an action: in the popup when it has nothing to ask, on the terminal otherwise.
func (m model) start(a *action) (tea.Model, tea.Cmd) {
	switch a.keys {
	case "m":
		return m.askMerge()
	case "p":
		return m.askSubmit("Publishing the stack", a, true)
	case "Y":
		return m.askSubmit(syncing, a, false)
	case "y", "rs":
		// Unable to prompt in the popup, git-spice warns about the branches it would ask to delete, and keeps them.
		return m.startJob(job{title: "Syncing"}, a.argv("")...)
	case "rba":
		return m.startJob(job{title: "Aborting the rebase"}, a.argv("")...)
	case "rr", "sr", "br", "usr", "dsr", "rbc":
		restacking := job{
			title: "Restacking",
			// What usually comes next: the restacked branches still have to be pushed.
			offer: choice{"p", "publish the stack"},
			then:  func(m model) (tea.Model, tea.Cmd) { return m.askSubmit("Publishing the stack", bound("p"), true) },
		}
		if a.keys == "rbc" {
			restacking.title = "Continuing the rebase"
		}
		return m.startJob(restacking, a.argv(m.target())...)
	}
	return m, a.run(m.target())
}

type model struct {
	s      state
	menu   menu
	job    job
	cursor int
	follow bool   // cursor tracks the checked-out branch until the user moves it
	typed  string // shorthand typed so far
	w, h   int
}

func (m model) Init() tea.Cmd { return load }

// target is the branch the user moved the cursor to, unless that is the
// checked-out one. A cursor that merely landed somewhere aims at nothing.
func (m model) target() string {
	if !m.follow && m.cursor < len(m.s.branches) && !m.s.branches[m.cursor].Current {
		return m.s.branches[m.cursor].Name
	}
	return ""
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
	case doneMsg:
		m.follow = true
		return m, load
	case tea.FocusMsg:
		return m, load
	case lineMsg:
		m.job.lines = append(m.job.lines, string(msg))
		if step.MatchString(string(msg)) {
			m.job.steps++
		}
		return m, m.job.next
	case exitMsg:
		m.job.done, m.job.err, m.job.took = true, msg.err, time.Since(m.job.started).Round(time.Second)
		m.follow = true
		return m, load
	case tickMsg: // only redraws the elapsed time
		if m.job.title != "" && !m.job.done {
			return m, tick()
		}
	case state:
		// A refresh can land after the user moved: keep their selection by name,
		// or a command meant for it would hit the checked-out branch instead.
		sel := ""
		if m.cursor < len(m.s.branches) {
			sel = m.s.branches[m.cursor].Name
		}
		m.s = msg
		cur, same := 0, -1
		for i, b := range msg.branches {
			if b.Current {
				cur = i
			}
			if b.Name == sel {
				same = i
			}
		}
		if m.follow = m.follow || same < 0; m.follow {
			m.cursor = cur
		} else {
			m.cursor = same
		}
	case tea.KeyPressMsg:
		k := msg.String()
		if m.job.title != "" {
			return m.jobKey(k)
		}
		if m.menu.title != "" {
			return m.menuKey(k)
		}
		switch {
		case k == "ctrl+c", k == "q" && m.typed == "":
			return m, tea.Quit
		case k == "ctrl+r":
			return m, load
		case k == "esc":
			m.typed = ""
		case k == "enter" && m.typed != "":
			a := bound(m.typed)
			m.typed = ""
			if a != nil {
				return m.start(a)
			}
		case k == "enter":
			if m.cursor < len(m.s.branches) {
				b := m.s.branches[m.cursor]
				if b.worktree != "" && !b.Current {
					// Git will not check out a branch another worktree holds: go to it instead.
					if err := os.Chdir(b.worktree); err != nil {
						m.menu = menu{title: err.Error()}
						return m, nil
					}
					m.follow = true
					return m, load
				}
				return m, run("git-spice branch checkout "+b.Name, true, "git-spice", "branch", "checkout", b.Name)
			}
		case m.typed == "" && (k == "j" || k == "down"):
			m.cursor, m.follow = max(0, min(m.cursor+1, len(m.s.branches)-1)), false
		case m.typed == "" && (k == "k" || k == "up"):
			m.cursor, m.follow = max(0, m.cursor-1), false
		case len(k) == 1:
			var a *action
			if m.typed, a = press(m.typed, k); a != nil {
				return m.start(a)
			}
		}
	}
	return m, nil
}

func fg(ansi string) lipgloss.Style { return lipgloss.NewStyle().Foreground(lipgloss.Color(ansi)) }

// The 16 ANSI colors only, so the palette follows the terminal's theme.
var (
	accent = fg("6").Bold(true)  // keys, cursor, checked-out branch
	title  = fg("12").Bold(true) // pane titles
	warn   = fg("3")             // needs your attention
	bad    = fg("1")             // broken or blocked
	good   = fg("2")             // went well
	hash   = fg("3")             // commit hashes, as in git log
	place  = fg("12")            // another worktree
	strong = lipgloss.NewStyle().Bold(true)
	dim    = lipgloss.NewStyle().Faint(true)
	pane   = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(0, 1)

	// PR states in GitHub's colors.
	prStyle = map[string]lipgloss.Style{"open": good, "merged": fg("5"), "closed": bad}
)

// rail is the piece of the tree drawn left of one branch: the lines passing
// by on their way down, the branch's own link to its base, and what continues
// beside the commit lines under it.
type rail struct{ pass, link, under string }

// rails draws the connectors for branches in tree order, tops first:
//
//	    ╭──  a branch with nothing on it
//	  ╭╌┴    one that carries the branch above, and needs restacking
//	  ├──    a second branch on the same base
//	╭─┴
func rails(bs []branch) []rail {
	open := map[int]bool{} // column → a line runs down through it to a base not drawn yet
	pass := func(cols int) string {
		var s strings.Builder
		for c := range cols {
			if open[c] {
				s.WriteString("│ ")
			} else {
				s.WriteString("  ")
			}
		}
		return s.String()
	}
	rs := make([]rail, len(bs))
	for i, b := range bs {
		if b.depth == 0 { // trunk: the node itself sits where the lines end
			rs[i].under = "  "
			continue
		}
		col := b.depth - 1
		corner, line := "╭", "─"
		if open[col] {
			corner = "├"
		}
		if b.Down != nil && b.Down.NeedsRestack {
			line = "╌" // the link to its base is broken
		}
		joint := line
		if open[col+1] {
			joint = "┴"
		}
		rs[i].pass, rs[i].link = pass(col), corner+line+joint
		open[col], open[col+1] = true, false
		rs[i].under = pass(col+1) + "   "
	}
	return rs
}

// row renders a branch for a pane width cells wide inside.
func row(b branch, r rail, selected bool, width int) string {
	cursor := "  "
	if selected {
		cursor = accent.Render("❯ ")
	}
	own := lipgloss.NewStyle() // other stacks stay in the background
	if !b.inStack {
		own = dim
	}
	link, node, name := own, own.Render("○"), own.Render(b.Name)
	if b.Down != nil && b.Down.NeedsRestack {
		link = warn
	}
	pr := dim // PR status unknown: not signed in, or the forge did not answer
	if c := b.Change; c != nil {
		if st, ok := prStyle[c.Status]; ok {
			pr = st
		}
		node = pr.Render("●")
	}
	switch {
	case b.Current:
		node, name = accent.Render("◉"), accent.Render(b.Name)
	case b.inStack:
		name = strong.Render(b.Name)
	}
	s := cursor + dim.Render(r.pass) + link.Render(r.link) + node + " " + name
	if b.Down != nil && b.Down.NeedsRestack {
		s += warn.Render(" needs restack")
	}
	switch c := b.Change; {
	case c != nil:
		s += pr.Render(strings.TrimRight(" "+c.ID+" "+c.Status, " "))
	case b.Down != nil && len(b.Commits) > 0:
		s += dim.Render(" not submitted")
	}
	if p := b.Push; p != nil && p.NeedsPush {
		s += warn.Render(fmt.Sprintf(" ↑%d ↓%d", p.Ahead, p.Behind))
	}
	if b.worktree != "" {
		where := "here"
		if !b.Current {
			where = filepath.Base(b.worktree)
		}
		// Right-aligned, and on a narrow pane the status gives way to it.
		right := place.Render("⌂ " + where)
		room := max(1, width-lipgloss.Width(right)-1)
		s = lipgloss.NewStyle().MaxWidth(room).Render(s)
		s += strings.Repeat(" ", room-lipgloss.Width(s)+1) + right
	}
	return s
}

func (m model) stacks(rows, width int) []string {
	switch {
	case !m.s.loaded:
		return []string{dim.Render("loading…")}
	case !m.s.inited:
		return []string{"git-spice is not set up here"}
	case m.s.err != "":
		return strings.Split(bad.Render(m.s.err), "\n")
	}
	var lines []string
	rs := rails(m.s.branches)
	top, bottom := 0, 0 // the selected branch: its row and its last commit
	for i, b := range m.s.branches {
		if i == m.cursor {
			top = len(lines)
		}
		lines = append(lines, row(b, rs[i], i == m.cursor, width))
		sha := hash
		if !b.inStack {
			sha = dim // other stacks stay in the background
		}
		for _, c := range b.Commits {
			lines = append(lines, "  "+dim.Render(rs[i].under)+sha.Render(fmt.Sprintf("%.7s", c.SHA))+dim.Render(" "+c.Subject))
		}
		if i == m.cursor {
			bottom = len(lines) - 1
		}
	}
	return scroll(lines, top, bottom, rows)
}

// scroll returns the window of rows lines that shows top..bottom, scrolled no
// further than needed. When that span is taller than the window, top wins.
func scroll(lines []string, top, bottom, rows int) []string {
	if rows <= 0 {
		return nil
	}
	start := min(max(0, bottom-rows+1), top)
	return lines[start:min(start+rows, len(lines))]
}

func (m model) keys() []string {
	var lines []string
	for _, a := range matches(m.typed) {
		if m.typed == "" && len(a.keys) > 1 {
			continue
		}
		keys := a.keys
		if len(matches(a.keys)) > 1 {
			keys += " ⏎" // also a prefix of longer shorthands: confirm with enter
		}
		line, desc := a.line(m.target()), a.desc
		if line != a.sh {
			desc += warn.Render(" → " + m.target()) // before the command, which a narrow pane clips
		}
		lines = append(lines, fmt.Sprintf("%s %s  %s", accent.Render(fmt.Sprintf("%-7s", keys)), desc, dim.Render(line)))
	}
	if m.typed == "" {
		k := accent.Render
		lines = append(lines, "", dim.Render("or type a git-spice shorthand:"),
			k("b…")+" branch   "+k("us…")+" upstack   "+k("ds…")+" downstack   "+k("s…")+" stack",
			k("c…")+" commit   "+k("r…")+" repo       "+k("rb…")+" rebase")
	}
	return lines
}

// box renders a titled pane of exactly w×h cells, clipping instead of wrapping.
func box(name string, lines []string, w, h int) string {
	clip := lipgloss.NewStyle().MaxWidth(w - 4)
	body := []string{title.Render(name)}
	for _, l := range lines {
		body = append(body, clip.Render(l))
	}
	return pane.Width(w).Height(h).MaxHeight(h).Render(strings.Join(body, "\n"))
}

func (m model) View() tea.View {
	var next []string
	sel := m.target()
	// Suggestions describe the checked-out stack; one that takes a branch would miss it from here.
	away := sel != "" && !m.s.branches[m.cursor].inStack
	for _, h := range suggest(m.s) {
		text := h.text
		switch {
		case m.s.rebasing:
			text = bad.Render(text)
		case h.keys == "":
			text = warn.Render(text) // blocked: there is no key to press
		}
		if a := bound(h.keys); away && a != nil && a.target != "" {
			text += warn.Render(" (select a branch of this stack first)")
		}
		next = append(next, fmt.Sprintf("%s %s", accent.Render(fmt.Sprintf("%-4s", h.keys)), text))
	}
	if next == nil {
		next = []string{dim.Render("nothing to suggest")}
	}
	left, bodyH := m.w*2/5, m.h-1
	nextH := len(next) + 3
	right := lipgloss.JoinVertical(lipgloss.Left,
		box("Next", next, m.w-left, nextH),
		box("Keys", m.keys(), m.w-left, bodyH-nextH))
	footer := dim.Render(" j/k select · ⏎ check out · esc cancel · ctrl+r refresh · q quit")
	switch {
	case m.job.title != "" && !m.job.done:
		footer = dim.Render(" ctrl+c cancels the command")
	case m.job.title != "", m.menu.title != "" && len(m.menu.choices) == 0:
		footer = dim.Render(" ⏎ continue")
	case m.menu.title != "":
		footer = dim.Render(" press a highlighted key, or j/k and ⏎ · esc cancel")
	case m.typed != "":
		footer = " " + accent.Render(m.typed) + dim.Render("…  ⏎ run · esc cancel")
	case sel != "":
		enter := "check it out"
		if m.s.branches[m.cursor].worktree != "" {
			enter = "go to its worktree"
		}
		footer = warn.Render(" commands that take a branch act on "+sel) + dim.Render(" · ⏎ "+enter+" · q quit")
	}
	stacks := "Stacks"
	if m.s.here != "" {
		stacks += " · ⌂ " + filepath.Base(m.s.here)
	}
	screen := lipgloss.JoinVertical(lipgloss.Left,
		lipgloss.JoinHorizontal(lipgloss.Top, box(stacks, m.stacks(bodyH-3, left-4), left, bodyH), right),
		footer)
	popup := ""
	switch {
	case m.job.title != "":
		popup = m.job.view(max(20, min(m.w-4, 100)), max(3, min(m.h-10, 12)))
	case m.menu.title != "":
		popup = m.menu.view()
	}
	if popup != "" {
		x, y := max(0, (m.w-lipgloss.Width(popup))/2), max(0, (m.h-lipgloss.Height(popup))/2)
		screen = lipgloss.NewCompositor(lipgloss.NewLayer(screen), lipgloss.NewLayer(popup).X(x).Y(y).Z(1)).Render()
	}
	v := tea.NewView(screen)
	v.AltScreen, v.ReportFocus = true, true
	return v
}

func main() {
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		// Go records the module version at build time: the tag for a release or go install, a pseudo-version otherwise.
		bi, _ := debug.ReadBuildInfo()
		fmt.Println("lazyspice", bi.Main.Version)
		return
	}
	for _, bin := range []string{"git", "git-spice"} {
		if _, err := exec.LookPath(bin); err != nil {
			fmt.Fprintln(os.Stderr, "lazyspice:", err)
			os.Exit(1)
		}
	}
	if _, err := out("git", "rev-parse", "--git-dir"); err != nil {
		fmt.Fprintln(os.Stderr, "lazyspice: not a git repository")
		os.Exit(1)
	}
	if _, err := tea.NewProgram(model{follow: true}).Run(); err != nil {
		fmt.Fprintln(os.Stderr, "lazyspice:", err)
		os.Exit(1)
	}
}
