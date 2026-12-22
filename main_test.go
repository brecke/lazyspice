package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// feat-b is checked out; "other" is a second stack on trunk.
const sample = `
{"name":"feat-c","down":{"name":"feat-b"},"commits":[{"sha":"1","subject":"c"}]}
{"name":"main","ups":[{"name":"feat-a"},{"name":"other"}]}
{"name":"feat-b","current":true,"down":{"name":"feat-a","needsRestack":true},"ups":[{"name":"feat-c"}],"commits":[{"sha":"2","subject":"b"}],"change":{"id":"#2","url":"u","status":"open"},"push":{"ahead":1,"behind":0,"needsPush":true}}
{"name":"other","down":{"name":"main","needsRestack":true},"commits":[{"sha":"3","subject":"o"}]}
{"name":"feat-a","down":{"name":"main"},"ups":[{"name":"feat-b"}],"change":{"id":"#1","url":"u","status":"merged"}}
`

func TestTree(t *testing.T) {
	bs, err := tree(sample)
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		name    string
		depth   int
		inStack bool
	}
	var got []row
	for _, b := range bs {
		got = append(got, row{b.Name, b.depth, b.inStack})
	}
	want := []row{{"feat-c", 3, true}, {"feat-b", 2, true}, {"feat-a", 1, true}, {"other", 1, false}, {"main", 0, false}}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestRails(t *testing.T) {
	// hotfix forks off feat-a next to feat-b, which carries feat-c and needs restacking.
	bs, err := tree(`
{"name":"main","ups":[{"name":"feat-a"},{"name":"other"}]}
{"name":"feat-a","down":{"name":"main"},"ups":[{"name":"feat-b"},{"name":"hotfix"}]}
{"name":"feat-b","down":{"name":"feat-a","needsRestack":true},"ups":[{"name":"feat-c"}]}
{"name":"feat-c","current":true,"down":{"name":"feat-b"}}
{"name":"hotfix","down":{"name":"feat-a"}}
{"name":"other","down":{"name":"main"}}
`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for i, r := range rails(bs) {
		got = append(got, r.pass+r.link+"● "+bs[i].Name, r.under+"commit")
	}
	want := []string{
		"    ╭──● feat-c",
		"    │    commit",
		"  ╭╌┴● feat-b",
		"  │    commit",
		"  ├──● hotfix",
		"  │    commit",
		"╭─┴● feat-a",
		"│    commit",
		"├──● other",
		"│    commit",
		"● main",
		"  commit",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestSuggest(t *testing.T) {
	bs, _ := tree(sample)
	cases := []struct {
		name string
		s    state
		want []string
	}{
		{"rebase wins", state{loaded: true, inited: true, rebasing: true, branches: bs}, []string{"rbc", "rba"}},
		{"not set up", state{loaded: true, remote: true}, []string{"i"}},
		// Setup and submit both need a remote: say so instead of suggesting a key that fails.
		{"not set up, no remote", state{loaded: true}, []string{""}},
		{"nowhere to submit", state{loaded: true, inited: true, head: "feat-b", branches: bs}, []string{"Y", "sr", ""}},
		// "other" needs a restack and a submit too, but is not in this stack.
		{"stack work", state{loaded: true, inited: true, remote: true, dirty: true, head: "feat-b", branches: bs}, []string{"Y", "sr", "p", "cc"}},
		{"untracked branch", state{loaded: true, inited: true, head: "loose", branches: bs[3:]}, []string{"t"}},
		{"clean", state{loaded: true, inited: true, head: "main", branches: []branch{{Name: "main", Current: true}}}, []string{"n"}},
	}
	for _, c := range cases {
		var got []string
		for _, h := range suggest(c.s) {
			got = append(got, h.keys)
			if h.keys != "" && bound(h.keys) == nil {
				t.Errorf("%s: suggested %q, which no action is bound to", c.name, h.keys)
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestLine(t *testing.T) {
	for keys, want := range map[string]string{
		"br":  "git-spice branch restack --branch feat-a",
		"bc":  "git-spice branch create --target feat-a",
		"bco": "git-spice branch checkout -- feat-a",
		"ss":  "git-spice stack submit", // takes no branch: stays on the checked-out one
	} {
		if got := bound(keys).line("feat-a"); got != want {
			t.Errorf("%s: got %q, want %q", keys, got, want)
		}
	}
	if got := bound("br").line(""); got != "git-spice branch restack" {
		t.Errorf("no selection: got %q", got)
	}
	// Aimed actions run as argv split on spaces, so they must be plain words.
	for _, a := range actions {
		if a.target != "" && strings.ContainsAny(a.sh, `'"$;&|`) {
			t.Errorf("%s takes a branch but %q needs a shell", a.keys, a.sh)
		}
	}
}

func TestSelectionSurvivesRefresh(t *testing.T) {
	bs, _ := tree(sample)
	refresh := state{loaded: true, inited: true, branches: bs}
	var m tea.Model = model{follow: true}
	m, _ = m.Update(refresh)
	if got := m.(model).target(); got != "" {
		t.Errorf("before any move: aimed at %q, want the checked-out branch", got)
	}
	m, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m, _ = m.Update(refresh) // one that was already in flight when the user moved
	if got := m.(model).target(); got != "feat-a" {
		t.Errorf("after moving down and a refresh: aimed at %q, want feat-a", got)
	}
	m, _ = m.Update(doneMsg{})
	m, _ = m.Update(refresh)
	if got := m.(model).target(); got != "" {
		t.Errorf("after a command: still aimed at %q", got)
	}
}

func TestWorktrees(t *testing.T) {
	where := places("worktree /r/repo\nHEAD 1\nbranch refs/heads/main\n\nworktree /r/wt-a\nHEAD 2\nbranch refs/heads/feat/a\n\nworktree /r/wt-detached\nHEAD 3\ndetached\n")
	if len(where) != 2 || where["main"] != "/r/repo" || where["feat/a"] != "/r/wt-a" {
		t.Errorf("places: got %v", where)
	}

	// Enter on a branch held by another worktree moves lazyspice there; it must not try to check it out here.
	other, _ := filepath.EvalSymlinks(t.TempDir())
	t.Chdir(t.TempDir())
	m := model{s: state{branches: []branch{{Name: "feat-a", worktree: other}, {Name: "main", Current: true}}}}
	if _, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter}); cmd == nil {
		t.Error("no refresh after moving to the other worktree")
	}
	if wd, _ := os.Getwd(); wd != other {
		t.Errorf("working directory is %s, want %s", wd, other)
	}
}

// drain feeds a job's output back into the model until the job has exited.
func drain(m tea.Model) model {
	for !m.(model).job.done {
		m, _ = m.Update(m.(model).job.next())
	}
	return m.(model)
}

func TestMergeMenus(t *testing.T) {
	t.Chdir(t.TempDir()) // "yes" really starts git: outside any repository it can only fail
	bs, _ := tree(sample)
	key := func(m tea.Model, k rune) (model, tea.Cmd) {
		next, cmd := m.Update(tea.KeyPressMsg{Code: k, Text: string(k)})
		return next.(model), cmd
	}
	// feat-b is checked out, but only the bottom of its stack can be merged.
	m, _ := key(model{s: state{loaded: true, inited: true, branches: bs}}, 'm')
	if !strings.Contains(m.menu.title, "feat-a #1 into main") {
		t.Errorf("method menu: got %q, want it to name feat-a #1 and main", m.menu.title)
	}
	if m, _ = key(m, 'r'); !strings.Contains(m.menu.title, "feat-a #1") || !strings.Contains(m.menu.title, "rebase") {
		t.Errorf("confirmation: got %q, want feat-a #1 and rebase", m.menu.title)
	}
	m, cmd := key(m, 'n')
	if m.menu.title != "" || cmd != nil {
		t.Errorf("no: menu %q, command %v; want closed and nothing run", m.menu.title, cmd != nil)
	}
	m, _ = key(m, 'm')
	m, _ = key(m, 's')
	if m, _ = key(m, 'y'); m.menu.title != "" || !strings.Contains(m.job.title, "feat-a #1") || m.job.offer.key != "Y" {
		t.Errorf("yes: menu %q, job %q offering %q; want the menu closed and the merge of feat-a #1 running, with Y offered after it", m.menu.title, m.job.title, m.job.offer.key)
	}
	drain(m)

	// Nothing mergeable: a message with no choices, so no key can start a merge.
	unsubmitted := []branch{bs[3], bs[4]} // "other" on main
	unsubmitted[0].Current = true
	for name, bs := range map[string][]branch{
		"on trunk": {{Name: "main", Current: true}},
		"no PR":    unsubmitted,
	} {
		m, _ := key(model{s: state{branches: bs}}, 'm')
		if m.menu.title == "" || len(m.menu.choices) != 0 {
			t.Errorf("%s: got menu %q with %d choices, want a message only", name, m.menu.title, len(m.menu.choices))
		}
		if _, cmd := key(m, 'y'); cmd != nil {
			t.Errorf("%s: y ran a command", name)
		}
	}
}

func TestPublishAsksAboutNewPRs(t *testing.T) {
	bs, _ := tree(sample) // feat-c is in the checked-out stack and has no PR; neither has "other", in another stack
	next, cmd := model{s: state{branches: bs}}.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	m := next.(model)
	if cmd != nil || m.job.title != "" {
		t.Fatal("publishing started before asking where the new PR's title and description come from")
	}
	if !strings.Contains(m.menu.title, "feat-c") || strings.Contains(m.menu.title, "other") || len(m.menu.choices) != 2 {
		t.Errorf("got menu %q with %d choices, want one about feat-c only", m.menu.title, len(m.menu.choices))
	}
}

func TestWhatAsksNothingRunsInThePopup(t *testing.T) {
	t.Chdir(t.TempDir()) // the restack really starts: outside any repository it can only fail
	bs, _ := tree(sample)
	var m tea.Model = model{s: state{branches: bs}, cursor: slices.IndexFunc(bs, func(b branch) bool { return b.Name == "feat-a" })}
	// "br" is also the start of "brn", so it waits for enter: both ways in must reach the popup.
	for _, k := range []tea.KeyPressMsg{{Code: 'b', Text: "b"}, {Code: 'r', Text: "r"}, {Code: tea.KeyEnter}} {
		m, _ = m.Update(k)
	}
	j := m.(model).job
	if j.title == "" || j.lines[0] != "$ git-spice branch restack --branch feat-a" || j.offer.key != "p" {
		t.Errorf("br on feat-a: job %q running %q, offering %q; want a restack of feat-a in the popup, with p offered after it", j.title, j.lines, j.offer.key)
	}
	drain(m)
	m, _ = model{s: state{branches: bs}, follow: true}.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	if m, _ = m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"}); m.(model).job.lines[0] != "$ git-spice repo restack" {
		t.Errorf("rr: got job %q, want the repo restack in the popup", m.(model).job.lines)
	}
	drain(m)
	for keys, want := range map[string]string{
		"rs":  "$ git-spice repo sync",
		"rbc": "$ git-spice rebase continue --no-edit", // git cannot open an editor in the popup
		"rba": "$ git-spice rebase abort",
	} {
		m = model{follow: true}
		for _, k := range keys {
			m, _ = m.Update(tea.KeyPressMsg{Code: k, Text: string(k)})
		}
		if j := m.(model).job; len(j.lines) == 0 || j.lines[0] != want {
			t.Errorf("%s: got job %q, want %q in the popup", keys, j.lines, want)
		}
		drain(m)
	}
}

func TestJob(t *testing.T) {
	started, _ := model{}.startJob(job{title: "t", total: 4}, "sh", "-c", `echo "INF a: restacked on main"; echo "ERR boom" >&2; echo "INF Created #1: url"; exit 3`)
	m := drain(started)
	if m.job.err == nil || m.job.steps != 2 || !slices.Equal(m.job.lines[1:], []string{"INF a: restacked on main", "ERR boom", "INF Created #1: url"}) {
		t.Errorf("got err %v, %d steps, lines %q; want a failure, 2 steps and both streams in order", m.job.err, m.job.steps, m.job.lines)
	}

	// Cancelling must stop the whole pipeline: a surviving sleep would hold the pipe open and hang here.
	// The sleep is forked before the line we wait for, so the signal cannot race its creation.
	started, _ = model{}.startJob(job{title: "t"}, "sh", "-c", "sleep 60 & echo started; wait; echo finished")
	started, _ = started.Update(started.(model).job.next())
	if _, cmd := started.Update(tea.KeyPressMsg{Code: 'q', Text: "q"}); cmd != nil {
		t.Error("q did something while a job was running")
	}
	started, _ = started.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if m = drain(started); m.job.err == nil || !slices.Equal(m.job.lines[1:], []string{"started", "WRN cancelled with ctrl+c"}) {
		t.Errorf("after ctrl+c: err %v, lines %q; want it killed after its first line", m.job.err, m.job.lines)
	}
	if closed, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter}); closed.(model).job.title != "" {
		t.Error("enter did not close the finished job")
	}

	// A follow-up is offered only once the job has succeeded.
	followed := job{title: "t", offer: choice{"Y", "next"}, then: func(m model) (tea.Model, tea.Cmd) {
		m.typed = "followed"
		return m, nil
	}}
	Y := tea.KeyPressMsg{Code: 'Y', Text: "Y"}
	for script, want := range map[string]string{"true": "followed", "false": ""} {
		started, _ = model{}.startJob(followed, "sh", "-c", script)
		after, _ := drain(started).Update(Y)
		if got := after.(model).typed; got != want {
			t.Errorf("Y after `%s`: follow-up ran = %v, want %v", script, got != "", want != "")
		}
	}
}

func TestScroll(t *testing.T) {
	lines := strings.Split("0123456789", "")
	for _, c := range []struct {
		top, bottom, rows int
		want              string
	}{
		{0, 2, 4, "0123"}, // already visible: no scrolling
		{7, 9, 4, "6789"}, // scrolled just far enough to show the last commit
		{3, 9, 4, "3456"}, // taller than the window: the branch row stays
		{2, 2, 20, "0123456789"},
		{5, 6, 0, ""}, // before the terminal reports its size
	} {
		if got := strings.Join(scroll(lines, c.top, c.bottom, c.rows), ""); got != c.want {
			t.Errorf("scroll(%d, %d, rows %d) = %q, want %q", c.top, c.bottom, c.rows, got, c.want)
		}
	}
}

func TestPress(t *testing.T) {
	seen := map[string]bool{}
	for _, a := range actions {
		if seen[a.keys] {
			t.Errorf("%q is bound twice", a.keys)
		}
		seen[a.keys] = true
	}
	// "bc" is complete but also a prefix of "bco": it has to wait for enter.
	typed, a := press("b", "c")
	if typed != "bc" || a != nil {
		t.Errorf(`press("b","c") = %q, %v; want pending "bc"`, typed, a)
	}
	if typed, a = press("bc", "o"); typed != "" || a == nil || a.sh != "git-spice branch checkout" {
		t.Errorf(`press("bc","o") = %q, %v; want branch checkout`, typed, a)
	}
	if typed, a = press("b", "z"); typed != "" || a != nil {
		t.Errorf(`press("b","z") = %q, %v; want reset`, typed, a)
	}
}
