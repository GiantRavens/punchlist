package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mergeableJSON(t *testing.T, cs *cloneSet, name string) (mergeableReply, bool) {
	t.Helper()
	out, ok := cs.pinTry(name, "mergeable", "--json")
	var reply mergeableReply
	if err := json.Unmarshal([]byte(out), &reply); err != nil {
		t.Fatalf("pin mergeable --json: %v\n%s", err, out)
	}
	return reply, ok
}

// Two branches note one ticket; once the first is on main, the second is
// told which ticket a forge will call conflicting, and merging main clears it.
func TestMergeableNamesTicketChangedOnBothSides(t *testing.T) {
	cs := newCloneSet(t, "alice", "bob")
	cs.pin("alice", "todo", "Touched by two")
	cs.pin("alice", "todo", "Touched by one")
	cs.commitAll("alice", "tickets")
	cs.push("alice")
	cs.git("bob", "pull", "origin", "main")

	cs.git("bob", "checkout", "-b", "bob-work")
	cs.pin("bob", "note", "1", "bob was here")
	cs.pin("bob", "note", "2", "only bob")
	cs.commitAll("bob", "bob's work")

	if reply, ok := mergeableJSON(t, cs, "bob"); !ok || len(reply.Tickets) != 0 {
		t.Fatalf("nothing has landed on main yet, got %+v ok=%v", reply, ok)
	}

	cs.pin("alice", "note", "1", "alice was here")
	cs.commitAll("alice", "alice's work")
	cs.push("alice")

	// origin/main is as of the last fetch: still nothing until bob fetches
	if reply, _ := mergeableJSON(t, cs, "bob"); len(reply.Tickets) != 0 {
		t.Fatalf("before a fetch the answer is the old one, got %+v", reply)
	}
	cs.git("bob", "fetch", "origin")
	reply, ok := mergeableJSON(t, cs, "bob")
	if ok {
		t.Error("pin mergeable should exit 1 when a ticket needs settling")
	}
	if len(reply.Tickets) != 1 || reply.Tickets[0].Title != "Touched by two" || reply.Tickets[0].ID != 1 {
		t.Fatalf("want the one ticket both changed, got %+v", reply.Tickets)
	}
	if reply.Against != "origin/main" || reply.Branch != "bob-work" || reply.Default != "main" {
		t.Errorf("branch, default and against: %+v", reply)
	}
	text, _ := cs.pinTry("bob", "mergeable")
	for _, want := range []string{"Touched by two", "git merge origin/main", "plain text"} {
		if !strings.Contains(text, want) {
			t.Errorf("the advice should hold %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Touched by one") {
		t.Errorf("a ticket only one side changed is not listed:\n%s", text)
	}

	// settle it by hand (no driver in this clone), then it is clean
	if _, err := cs.gitTry("bob", "merge", "origin/main"); err == nil {
		t.Fatal("plain git should conflict on the ticket; the premise of the command")
	}
	cs.pin("bob", "resolve")
	cs.commitAll("bob", "merge main")
	if reply, ok := mergeableJSON(t, cs, "bob"); !ok || len(reply.Tickets) != 0 {
		t.Fatalf("after merging main nothing is left, got %+v ok=%v", reply, ok)
	}
}

// Code both sides changed is git's business, a private ticket never travels,
// and a README under tasks/ of a folder that is no pin scope is not a ticket.
func TestMergeableListsOnlyTicketsThatTravel(t *testing.T) {
	cs := newCloneSet(t, "alice", "bob")
	write := func(name, rel, text string) {
		t.Helper()
		path := filepath.Join(cs.dir(name), rel)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("alice", "code.txt", "one\n")
	write("alice", "docs/tasks/readme.md", "one\n")
	write("alice", "tasks/sub/deep.md", "one\n")
	cs.commitAll("alice", "files")
	cs.push("alice")
	cs.git("bob", "pull", "origin", "main")
	cs.git("bob", "checkout", "-b", "bob-work")
	for _, who := range []string{"alice", "bob"} {
		write(who, "code.txt", who+"\n")
		write(who, "docs/tasks/readme.md", who+"\n")
		write(who, "tasks/sub/deep.md", who+"\n")
		cs.commitAll(who, who+" edits")
	}
	cs.push("alice")
	cs.git("bob", "fetch", "origin")
	if reply, ok := mergeableJSON(t, cs, "bob"); !ok || len(reply.Tickets) != 0 {
		t.Fatalf("none of those is a ticket, got %+v", reply.Tickets)
	}
}

func TestMergeableOnDefaultBranchAndOutsideGit(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "todo", "A ticket")
	cs.commitAll("alice", "ticket")
	// main ahead of origin/main, nothing landed there: nothing to settle
	if reply, ok := mergeableJSON(t, cs, "alice"); !ok || len(reply.Tickets) != 0 {
		t.Fatalf("got %+v ok=%v", reply, ok)
	}
	// main behind and ahead of origin/main with the same ticket: a pull will
	// meet the same conflict, so it is named here too
	cs.git("alice", "push", "origin", "HEAD:main")
	cs.pin("alice", "note", "1", "pushed from elsewhere")
	cs.commitAll("alice", "elsewhere")
	cs.git("alice", "push", "origin", "HEAD:main")
	cs.git("alice", "reset", "--hard", "HEAD~1")
	cs.pin("alice", "note", "1", "local")
	cs.commitAll("alice", "local")
	if reply, ok := mergeableJSON(t, cs, "alice"); ok || len(reply.Tickets) != 1 {
		t.Fatalf("main diverged from origin/main on a ticket: got %+v ok=%v", reply, ok)
	}

	bare := t.TempDir()
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	if err := os.Chdir(bare); err != nil {
		t.Fatal(err)
	}
	exitCode = 0
	if _, err := executeCommand("mergeable", "--hook"); err != nil || exitCode != 0 {
		t.Errorf("as a hook outside git it must stay silent and succeed: %v exit %d", err, exitCode)
	}
	exitCode = 0
}

// The pre-push hook prints the warning and lets the push through.
func TestPrePushHookWarnsAndDoesNotStopThePush(t *testing.T) {
	bin := buildPin(t)
	cs := newCloneSet(t, "alice", "bob")
	cs.pin("alice", "todo", "Touched by two")
	cs.commitAll("alice", "ticket")
	cs.push("alice")
	cs.git("bob", "pull", "origin", "main")
	if out, err := runBuiltPin(cs, bin, "bob", "hooks", "install"); err != nil {
		t.Fatalf("hooks install: %v\n%s", err, out)
	}
	cs.git("bob", "checkout", "-b", "bob-work")
	cs.pin("bob", "note", "1", "bob was here")
	cs.commitAll("bob", "bob's work")
	out, err := cs.gitTry("bob", "push", "origin", "bob-work")
	if err != nil || strings.Contains(out, "pin:") {
		t.Fatalf("a push with nothing to settle is quiet: %v\n%s", err, out)
	}
	cs.pin("alice", "note", "1", "alice was here")
	cs.commitAll("alice", "alice's work")
	cs.push("alice")
	cs.git("bob", "fetch", "origin")
	cs.pin("bob", "note", "1", "more from bob")
	cs.commitAll("bob", "more")
	out, err = cs.gitTry("bob", "push", "origin", "bob-work")
	if err != nil {
		t.Fatalf("the hook must not stop the push: %v\n%s", err, out)
	}
	for _, want := range []string{"pin: 1 ticket has changed both on branch bob-work and on origin/main", "Touched by two", "git merge origin/main", "The push goes ahead."} {
		if !strings.Contains(out, want) {
			t.Errorf("the push should print %q:\n%s", want, out)
		}
	}
	// with the driver installed, the advised merge goes through on its own
	if out, err := cs.gitTry("bob", "merge", "origin/main"); err != nil {
		t.Fatalf("git merge origin/main with the driver: %v\n%s", err, out)
	}
	out, err = cs.gitTry("bob", "push", "origin", "bob-work")
	if err != nil || strings.Contains(out, "pin:") {
		t.Fatalf("after the merge the push is quiet: %v\n%s", err, out)
	}
}

// diverged sets up the review's standing case: bob on branch feat and alice
// on main have both noted ticket 1, alice has pushed, bob has fetched.
func diverged(t *testing.T, bin string) *cloneSet {
	t.Helper()
	cs := newCloneSet(t, "alice", "bob")
	cs.pin("alice", "todo", "First ticket")
	cs.pin("alice", "todo", "Second ticket")
	cs.commitAll("alice", "tickets")
	cs.push("alice")
	cs.git("bob", "pull", "origin", "main")
	if bin != "" {
		if out, err := runBuiltPin(cs, bin, "bob", "hooks", "install"); err != nil {
			t.Fatalf("hooks install: %v\n%s", err, out)
		}
	}
	cs.git("bob", "checkout", "-b", "feat")
	cs.pin("bob", "note", "1", "bob was here")
	cs.commitAll("bob", "bob's work")
	cs.pin("alice", "note", "1", "alice was here")
	cs.commitAll("alice", "alice's work")
	cs.push("alice")
	cs.git("bob", "fetch", "origin")
	return cs
}

// Review finding 1: the recorded pin is gone and the one on PATH is older
// and has no `mergeable`. The push must still go through, quietly.
func TestPrePushHookNeverStopsAPushWhenPinCannotRunIt(t *testing.T) {
	bin := buildPin(t)
	cs := diverged(t, bin)
	hook := filepath.Join(cs.dir("bob"), ".git", "hooks", "pre-push")
	text, err := os.ReadFile(hook)
	if err != nil {
		t.Fatal(err)
	}
	// stand in an "older pin": a program that fails loudly on any command
	old := filepath.Join(cs.base, "oldpin")
	if err := os.WriteFile(old, []byte("#!/bin/sh\necho \"Whoops. There was an error\" >&2\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte(strings.Replace(string(text), "PIN='"+bin+"'", "PIN='"+old+"'", 1)), 0755); err != nil {
		t.Fatal(err)
	}
	out, err := cs.gitTry("bob", "push", "origin", "feat")
	if err != nil {
		t.Fatalf("the push was stopped: %v\n%s", err, out)
	}
	if strings.Contains(out, "Whoops") {
		t.Errorf("an older pin's error should not be shown in the push:\n%s", out)
	}
}

// Review finding 2: the hook answers for what is pushed, not for HEAD.
func TestPrePushHookJudgesWhatIsPushed(t *testing.T) {
	bin := buildPin(t)
	cs := diverged(t, bin)
	cs.git("bob", "branch", "clean", "origin/main")
	cs.git("bob", "tag", "v1")
	quiet := [][]string{
		{"push", "origin", "v1"},
		{"push", "origin", "clean"},
		{"push", "origin", "--delete", "clean"},
	}
	for _, args := range quiet {
		out, err := cs.gitTry("bob", args...)
		if err != nil || strings.Contains(out, "pin:") {
			t.Errorf("git %s should push without a warning: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	// from another branch, under another name: still the conflicting commits
	cs.git("bob", "checkout", "clean")
	out, err := cs.gitTry("bob", "push", "origin", "feat:feat2")
	if err != nil || !strings.Contains(out, "First ticket") || !strings.Contains(out, "branch feat2") {
		t.Errorf("pushing feat as feat2 from elsewhere should warn about it: %v\n%s", err, out)
	}
}

// Review finding 3: the same change on both sides is nothing to settle.
func TestMergeableIgnoresIdenticalChangeOnBothSides(t *testing.T) {
	cs := newCloneSet(t, "bob")
	cs.pin("bob", "todo", "First ticket")
	cs.commitAll("bob", "ticket")
	cs.push("bob")
	cs.git("bob", "checkout", "-b", "feat")
	cs.pin("bob", "note", "1", "one")
	cs.commitAll("bob", "n1")
	cs.git("bob", "checkout", "main")
	cs.git("bob", "merge", "--squash", "feat")
	cs.git("bob", "commit", "-m", "squash")
	cs.push("bob")
	cs.git("bob", "checkout", "feat")
	if err := os.WriteFile(filepath.Join(cs.dir("bob"), "other.txt"), []byte("x\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cs.commitAll("bob", "follow-up")
	cs.git("bob", "fetch", "origin")
	if reply, ok := mergeableJSON(t, cs, "bob"); !ok || len(reply.Tickets) != 0 {
		t.Fatalf("a squash of this branch is on main; nothing differs: %+v", reply.Tickets)
	}
}

// Review findings 4, 6 and 8: a README is not a ticket; a ticket one side
// removed is listed, marked, and not promised to the driver; a path is never
// printed raw.
func TestMergeableRemovedTicketsAndNonTickets(t *testing.T) {
	cs := diverged(t, "")
	readme := filepath.Join("tasks", "README.md")
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(cs.dir(name), readme), []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("alice", "a\nb\nc\n")
	cs.commitAll("alice", "readme")
	cs.push("alice")
	cs.git("bob", "merge", "-X", "theirs", "origin/main")
	write("bob", "a\nb\nc by bob\n")
	cs.git("bob", "rm", "-q", "tasks/002-second-ticket.md")
	cs.commitAll("bob", "bob edits the readme and removes ticket 2")
	write("alice", "a by alice\nb\nc\n")
	cs.pin("alice", "note", "2", "still wanted")
	cs.commitAll("alice", "alice edits both")
	cs.push("alice")
	cs.git("bob", "fetch", "origin")

	reply, ok := mergeableJSON(t, cs, "bob")
	if ok || len(reply.Tickets) != 1 {
		t.Fatalf("want only the removed ticket, got %+v", reply.Tickets)
	}
	got := reply.Tickets[0]
	if got.RemovedOn != "branch" || got.Title != "Second ticket" || got.ID != 2 {
		t.Errorf("the removed ticket should be named from the side that has it: %+v", got)
	}
	text, _ := cs.pinTry("bob", "mergeable")
	if !strings.Contains(text, "removed, renamed or made private on this branch") || !strings.Contains(text, "you choose which side stands") {
		t.Errorf("the advice should say the driver cannot settle a removal:\n%s", text)
	}
	if strings.Contains(text, "Settle it here") {
		t.Errorf("with only a removal listed, the driver is not the answer:\n%s", text)
	}
}

// Review finding 7: no origin/HEAD and no local main, but origin/main is
// here; and a default that cannot be named says how to name it.
func TestMergeableFindsTheDefaultBranchWithoutOriginHead(t *testing.T) {
	cs := diverged(t, "")
	cs.git("bob", "remote", "set-head", "origin", "--delete")
	cs.git("bob", "branch", "-D", "main")
	reply, _ := mergeableJSON(t, cs, "bob")
	if reply.Against != "origin/main" || len(reply.Tickets) != 1 {
		t.Errorf("origin/main is fetched and should be used: %+v", reply)
	}
	cs.git("bob", "update-ref", "-d", "refs/remotes/origin/main")
	out, ok := cs.pinTry("bob", "mergeable")
	if !ok || !strings.Contains(out, "git remote set-head origin -a") {
		t.Errorf("with no default to name, say how to name one: ok=%v\n%s", ok, out)
	}
}

func TestPushedBranchesReadsTheHookInput(t *testing.T) {
	zero := strings.Repeat("0", 40)
	in := strings.Join([]string{
		"refs/heads/feat aaa refs/heads/feat " + zero,
		"refs/tags/v1 bbb refs/tags/v1 " + zero,
		"(delete) " + zero + " refs/heads/old ccc",
		"refs/heads/x aaa refs/heads/y ddd",
		"garbage",
	}, "\n")
	tips, names := pushedBranches(strings.NewReader(in))
	if len(tips) != 1 || tips[0] != "aaa" || names["aaa"] != "y" {
		t.Errorf("want the one pushed commit, named by its last remote branch: %v %v", tips, names)
	}
}
