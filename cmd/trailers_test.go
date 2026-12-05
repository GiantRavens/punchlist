package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRewriteTrailers(t *testing.T) {
	resolve := func(n int) (string, error) {
		switch n {
		case 94:
			return "k7f3qa", nil
		case 12:
			return "mmmmmm", nil
		case 7:
			return "7", nil // a shared number with no key stays a number
		}
		return "", errors.New("no ticket")
	}
	msg := "Fix the importer\n\nIt mentions pin: 94 in prose, which is not a trailer line start.\n\nPin: 94, #12 kzzzzz\ncloses-pin: 7\nSigned-off-by: someone\n" +
		scissorsLine + "\nPin: 999\n"
	out, changes, err := rewriteTrailers(msg, resolve)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Pin: k7f3qa, mmmmmm, kzzzzz\n", "closes-pin: 7\n", "It mentions pin: 94 in prose", "Signed-off-by: someone", scissorsLine + "\nPin: 999\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("the rewritten message should hold %q:\n%s", want, out)
		}
	}
	if len(changes) != 2 {
		t.Errorf("two numbers were rewritten: %v", changes)
	}
	if _, _, err := rewriteTrailers("x\n\nCloses-Pin: 500\n", resolve); err == nil {
		t.Error("a number that names no ticket must be an error")
	}
	refs := draftTrailers(out) // a draft: nothing below the scissors line counts
	if len(refs) != 4 || refs[0].Token != "k7f3qa" || refs[0].Closes || !refs[3].Closes || refs[3].Token != "7" {
		t.Errorf("parseTrailers read the message wrongly: %+v", refs)
	}
}

// commitFile makes a change and commits it with the given message, through
// git's own hooks. It returns git's output and error.
func commitFile(cs *cloneSet, name, file, msg string) (string, error) {
	cs.t.Helper()
	path := filepath.Join(cs.dir(name), file)
	prev, _ := os.ReadFile(path)
	if err := os.WriteFile(path, append(prev, []byte("a line\n")...), 0644); err != nil {
		cs.t.Fatal(err)
	}
	cs.git(name, "add", "-A")
	return cs.gitTry(name, "commit", "-m", msg)
}

// pin #62 acceptance 1 and 2: a commit written with Pin: N is recorded with
// the ticket's key, an unknown number stops the commit, and pin log lists
// the commits that cite the ticket.
func TestCommitTrailerIsRewrittenToTheKeyAndPinLogListsIt(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "keys", "local")
	cs.pin("alice", "todo", "stream the importer")
	cs.pin("alice", "todo", "another ticket")
	key := showJSON(cs, "alice", "1").Key
	cs.pin("alice", "hooks", "install", "--pin", pinBin)
	cs.commitAll("alice", "two tickets")

	if out, err := commitFile(cs, "alice", "importer.go", "Stream the file\n\nPin: 1"); err != nil {
		t.Fatalf("the commit should go through: %v\n%s", err, out)
	}
	if msg := cs.git("alice", "log", "-1", "--format=%B"); !strings.Contains(msg, "Pin: "+key) || strings.Contains(msg, "Pin: 1") {
		t.Fatalf("the recorded message should name the key %s, not the number:\n%s", key, msg)
	}
	if out, err := commitFile(cs, "alice", "importer.go", "Finish it\n\nCloses-Pin: #1"); err != nil {
		t.Fatalf("the commit should go through: %v\n%s", err, out)
	}

	before := cs.git("alice", "rev-parse", "HEAD")
	out, err := commitFile(cs, "alice", "importer.go", "Oops\n\nPin: 99")
	if err == nil {
		t.Fatalf("a number that names no ticket must stop the commit:\n%s", out)
	}
	if !strings.Contains(out, "99") || !strings.Contains(out, "stopped") {
		t.Errorf("the refusal should say which number and that the commit was stopped:\n%s", out)
	}
	if after := cs.git("alice", "rev-parse", "HEAD"); after != before {
		t.Fatal("the refused commit was recorded anyway")
	}
	cs.git("alice", "reset", "-q", "--hard")

	// a commit with no trailer, and one that already names a key, pass untouched
	if out, err := commitFile(cs, "alice", "other.go", "Unrelated work"); err != nil {
		t.Fatalf("a commit with no trailer must not be stopped: %v\n%s", err, out)
	}
	if out, err := commitFile(cs, "alice", "other.go", "By key\n\nPin: "+key); err != nil {
		t.Fatalf("a commit that names the key must pass: %v\n%s", err, out)
	}

	for _, ref := range []string{"1", key} {
		log := cs.pin("alice", "log", ref)
		for _, want := range []string{"Stream the file", "Finish it  (closes)", "By key"} {
			if !strings.Contains(log, want) {
				t.Errorf("pin log %s should list %q:\n%s", ref, want, log)
			}
		}
		if strings.Contains(log, "Unrelated work") || strings.Contains(log, "two tickets") {
			t.Errorf("pin log %s lists a commit that does not cite the ticket:\n%s", ref, log)
		}
	}
	if log := cs.pin("alice", "log", "2"); !strings.Contains(log, "No commit cites task 2") {
		t.Errorf("a ticket nothing cites should say so:\n%s", log)
	}
}

// pin #62 acceptance 3: a commit with Closes-Pin does nothing on a branch,
// and when it is merged to the default branch the ticket is DONE with the
// commit hash in its log. The change is left for a person to commit.
func TestClosesPinClosesTheTicketWhenItLandsOnTheDefaultBranch(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "keys", "local")
	cs.pin("alice", "todo", "stream the importer")
	cs.pin("alice", "todo", "fix the parser")
	cs.pin("alice", "todo", "done straight on main")
	cs.pin("alice", "hooks", "install", "--pin", pinBin)
	cs.commitAll("alice", "three tickets")

	cs.git("alice", "checkout", "-q", "-b", "feature")
	if out, err := commitFile(cs, "alice", "importer.go", "Stream the file\n\nCloses-Pin: 1"); err != nil {
		t.Fatalf("commit on the branch: %v\n%s", err, out)
	}
	hash := strings.TrimSpace(cs.git("alice", "rev-parse", "--short=12", "HEAD"))
	if st := showJSON(cs, "alice", "1"); st.State != "TODO" {
		t.Fatalf("a branch is a proposal: the ticket must not close until the work lands: %+v", st)
	}

	cs.git("alice", "checkout", "-q", "main")
	if out, err := cs.gitTry("alice", "merge", "--no-ff", "--no-edit", "feature"); err != nil {
		t.Fatalf("merge: %v\n%s", err, out)
	}
	if st := showJSON(cs, "alice", "1"); st.State != "DONE" {
		t.Fatalf("merging the commit to the default branch should close the ticket: %+v", st)
	}
	raw := cs.read("alice", oneTicket(cs, "alice", "stream-the-importer"))
	if !strings.Contains(raw, fmt.Sprintf("Closed by commit %s (Closes-Pin, authored ", hash)) || !strings.Contains(raw, "State changed from TODO to DONE") {
		t.Fatalf("the ticket's log should hold the commit that closed it (%s):\n%s", hash, raw)
	}
	if status := cs.git("alice", "status", "--porcelain"); !strings.Contains(status, "stream-the-importer") {
		t.Fatalf("pin never commits: the ticket change should be waiting in the working tree:\n%s", status)
	}
	if st := showJSON(cs, "alice", "2"); st.State != "TODO" {
		t.Errorf("a ticket nothing closed should be untouched: %+v", st)
	}
	cs.commitAll("alice", "close the ticket")

	// a fast-forward brings the commit in with no merge commit
	cs.git("alice", "checkout", "-q", "-b", "feature2")
	commitFile(cs, "alice", "parser.go", "Fix the parser\n\nCloses-Pin: 2")
	cs.git("alice", "checkout", "-q", "main")
	cs.git("alice", "merge", "--ff-only", "feature2")
	if st := showJSON(cs, "alice", "2"); st.State != "DONE" {
		t.Fatalf("a fast-forward to the default branch should close the ticket too: %+v", st)
	}
	cs.commitAll("alice", "close the second")

	// a commit made on the default branch itself
	if out, err := commitFile(cs, "alice", "direct.go", "Do it on main\n\nCloses-Pin: 3"); err != nil {
		t.Fatalf("commit on main: %v\n%s", err, out)
	}
	if st := showJSON(cs, "alice", "3"); st.State != "DONE" {
		t.Fatalf("a commit on the default branch should close the ticket: %+v", st)
	}
	cs.commitAll("alice", "close the third")

	// reopened on purpose: the same commit does not close it a second time
	cs.pin("alice", "todo", "1")
	out := cs.pin("alice", "close-merged")
	if st := showJSON(cs, "alice", "1"); st.State != "TODO" {
		t.Fatalf("a ticket someone reopened must stay open:\n%s\n%+v", out, st)
	}
	if !strings.Contains(out, "No ticket to close") {
		t.Errorf("run by hand with nothing to do, it should say so:\n%s", out)
	}
}

// Every hook is installed, reported and removed together, and the ones that
// run after the fact do nothing rather than fail when pin is gone.
func TestAllHooksInstallAndUninstall(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "hooks", "install", "--pin", pinBin)
	hooks := filepath.Join(cs.dir("alice"), ".git", "hooks")
	for _, name := range []string{"pre-commit", "pre-merge-commit", "commit-msg", "post-commit", "post-merge", "post-rewrite", "pre-push"} {
		raw, err := os.ReadFile(filepath.Join(hooks, name))
		if err != nil || !strings.Contains(string(raw), hookMarker) {
			t.Errorf("%s should be installed: %v", name, err)
		}
	}
	post, _ := os.ReadFile(filepath.Join(hooks, "post-merge"))
	if !strings.Contains(string(post), "exit 0") || strings.Contains(string(post), "exit 1") {
		t.Errorf("a hook that runs after the fact must not fail when pin is missing:\n%s", post)
	}
	guard, _ := os.ReadFile(filepath.Join(hooks, "commit-msg"))
	if !strings.Contains(string(guard), "exit 1") || !strings.Contains(string(guard), `trailers "$1"`) {
		t.Errorf("commit-msg should pass the message file and refuse without pin:\n%s", guard)
	}
	cs.pin("alice", "hooks", "uninstall")
	for _, name := range guardHooks {
		if _, err := os.Stat(filepath.Join(hooks, name)); err == nil {
			t.Errorf("uninstall left %s behind", name)
		}
	}
}

// What the adversarial review of pin #62 found (2026-11-30), a test each.

// pinAt runs pin with dir as the working directory.
func pinAt(t *testing.T, dir string, args ...string) (string, bool) {
	t.Helper()
	wd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(wd)
	resetKeyScanCache()
	resetIndexCache()
	exitCode = 0
	out, err := executeCommand(args...)
	ok := err == nil && exitCode == 0
	exitCode = 0
	return out, ok
}

// A sentence is not a trailer, and the subject line never is.
func TestProseIsNotATrailer(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "keys", "local")
	cs.pin("alice", "todo", "a ticket")
	cs.pin("alice", "hooks", "install", "--pin", pinBin)
	cs.commitAll("alice", "a ticket")
	for _, msg := range []string{
		"pin: 99 problems but a build ain't one",
		"Tidy up\n\nPin: 2 of the 3 issues are fixed here",
		"Tidy up\n\nPin: +2\nPin: 99999999999999999999",
		"Tidy up\n\nThe pin: 99 in the middle of a line is nothing",
	} {
		out, err := commitFile(cs, "alice", "x.go", msg)
		if err != nil {
			t.Errorf("a sentence must not stop the commit (%q): %v\n%s", msg, err, out)
			continue
		}
		if got := strings.TrimSpace(cs.git("alice", "log", "-1", "--format=%B")); got != msg {
			t.Errorf("the message should be recorded as written:\n%q\ngot\n%q", msg, got)
		}
	}
	if refs := parseTrailers("Pin: kaaaab\n\nbody\n"); len(refs) != 0 {
		t.Errorf("a subject that looks like a trailer is still the subject: %+v", refs)
	}
	if refs := parseTrailers("Squashed commit of the following:\n\ncommit abc\n\n    Fix it\n\n    Closes-Pin: kaaaab\n"); len(refs) != 1 || !refs[0].Closes {
		t.Errorf("a trailer git indented into a squash message should be read: %+v", refs)
	}
}

// The commit just made is what is looked at: all of a merge concluded by
// hand, and not some older commit when the new one cites nothing.
func TestCloseLooksAtTheRightCommits(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "keys", "local")
	cs.pin("alice", "todo", "first")
	cs.pin("alice", "todo", "second")
	cs.pin("alice", "todo", "third")
	cs.pin("alice", "hooks", "install", "--pin", pinBin)
	os.WriteFile(filepath.Join(cs.dir("alice"), "shared.txt"), []byte("base\n"), 0644)
	cs.commitAll("alice", "three tickets")

	// a merge that conflicts and is concluded with `git commit`
	cs.git("alice", "checkout", "-q", "-b", "feature")
	os.WriteFile(filepath.Join(cs.dir("alice"), "shared.txt"), []byte("feature\n"), 0644)
	cs.git("alice", "add", "-A")
	cs.git("alice", "commit", "-q", "-m", "one\n\nCloses-Pin: 1")
	commitFile(cs, "alice", "f.go", "two\n\nCloses-Pin: 2")
	cs.git("alice", "checkout", "-q", "main")
	os.WriteFile(filepath.Join(cs.dir("alice"), "shared.txt"), []byte("main\n"), 0644)
	cs.git("alice", "add", "-A")
	cs.git("alice", "commit", "-q", "-m", "main changes it too")
	if _, err := cs.gitTry("alice", "merge", "--no-edit", "feature"); err == nil {
		t.Fatal("the fixture should conflict")
	}
	os.WriteFile(filepath.Join(cs.dir("alice"), "shared.txt"), []byte("both\n"), 0644)
	cs.git("alice", "add", "-A")
	if out, err := cs.gitTry("alice", "commit", "--no-edit"); err != nil {
		t.Fatalf("concluding the merge: %v\n%s", err, out)
	}
	for _, n := range []string{"1", "2"} {
		if st := showJSON(cs, "alice", n); st.State != "DONE" {
			t.Fatalf("a merge concluded by hand should close every ticket it brought (%s): %+v", n, st)
		}
	}

	// throw the close away; an unrelated commit must not bring it back
	cs.git("alice", "checkout", "--", "tasks")
	if out, err := commitFile(cs, "alice", "unrelated.go", "Unrelated work"); err != nil {
		t.Fatalf("commit: %v\n%s", err, out)
	}
	if st := showJSON(cs, "alice", "1"); st.State != "TODO" {
		t.Fatalf("a commit that cites nothing closed a ticket an older commit cited: %+v", st)
	}

	// a squash merge carries the trailer indented inside its message
	cs.git("alice", "checkout", "-q", "-b", "f3")
	commitFile(cs, "alice", "g.go", "three\n\nCloses-Pin: 3")
	cs.git("alice", "checkout", "-q", "main")
	cs.git("alice", "merge", "--squash", "f3")
	if out, err := cs.gitTry("alice", "commit", "--no-edit"); err != nil {
		t.Fatalf("squash commit: %v\n%s", err, out)
	}
	if st := showJSON(cs, "alice", "3"); st.State != "DONE" {
		t.Fatalf("a squash merge should close the ticket: %+v", st)
	}
}

// `git pull --rebase` with local commits runs neither post-merge nor
// post-commit; post-rewrite covers it.
func TestPullRebaseClosesWhatItBringsIn(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice", "bob")
	cs.pin("alice", "keys", "local")
	cs.pin("alice", "todo", "upstream work")
	cs.commitAll("alice", "a ticket")
	cs.push("alice")
	cs.pullMerge("bob")
	cs.pin("bob", "hooks", "install", "--pin", pinBin)
	key := showJSON(cs, "alice", "1").Key

	commitFile(cs, "alice", "up.go", "Do it\n\nCloses-Pin: "+key)
	cs.push("alice")
	commitFile(cs, "bob", "local.go", "Bob's own commit")
	if out, err := cs.gitTry("bob", "pull", "--rebase", "origin", "main"); err != nil {
		t.Fatalf("pull --rebase: %v\n%s", err, out)
	}
	if st := showJSON(cs, "bob", key); st.State != "DONE" {
		t.Fatalf("a closer pulled in by a rebase should close the ticket: %+v", st)
	}
}

// A number means a ticket only within a scope. With two scopes in one repo
// it is looked up in the scope the commit's files are in, never another.
func TestNumbersAreResolvedInTheCommitsOwnScope(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice")
	top := cs.dir("alice")
	cs.pin("alice", "keys", "local")
	cs.pin("alice", "todo", "the top scope's ticket one")
	sub := filepath.Join(top, "sub")
	os.MkdirAll(sub, 0755)
	if out, ok := pinAt(t, sub, "init"); !ok {
		t.Fatalf("init sub scope: %s", out)
	}
	pinAt(t, sub, "keys", "local")
	pinAt(t, sub, "todo", "the sub scope's ticket one")
	cs.pin("alice", "hooks", "install", "--pin", pinBin)
	cs.commitAll("alice", "two scopes")
	subShow, _ := pinAt(t, sub, "show", "1", "--json")
	if !strings.Contains(subShow, "the sub scope's ticket one") {
		t.Fatalf("fixture: %s", subShow)
	}
	subKey := subShow[strings.Index(subShow, `"key": "`)+8:]
	subKey = subKey[:strings.Index(subKey, `"`)]
	topKey := showJSON(cs, "alice", "1").Key

	if out, err := commitFile(cs, "alice", "sub/code.go", "Work in sub\n\nCloses-Pin: 1"); err != nil {
		t.Fatalf("commit: %v\n%s", err, out)
	}
	msg := cs.git("alice", "log", "-1", "--format=%B")
	if !strings.Contains(msg, "Closes-Pin: "+subKey) || strings.Contains(msg, topKey) {
		t.Fatalf("the number should mean the sub scope's ticket (%s), not the top scope's (%s):\n%s", subKey, topKey, msg)
	}
	if st := showJSON(cs, "alice", "1"); st.State != "TODO" {
		t.Fatalf("the top scope's ticket one must not be closed by a commit about sub: %+v", st)
	}
	if out, _ := pinAt(t, sub, "show", "1", "--json"); !strings.Contains(out, `"state": "DONE"`) {
		t.Fatalf("the sub scope's ticket should be closed:\n%s", out)
	}
	if log := cs.pin("alice", "log", "1"); !strings.Contains(log, "No commit cites") {
		t.Errorf("pin log in the top scope lists a commit about another scope's ticket:\n%s", log)
	}
}

// The default branch need not be main, and need not have an origin. And the
// record of which commit closed a ticket does not depend on how long git
// makes its abbreviations today.
func TestDefaultBranchAndStableHash(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.git("alice", "remote", "remove", "origin")
	cs.git("alice", "branch", "-m", "trunk")
	cs.pin("alice", "keys", "local")
	cs.pin("alice", "todo", "on trunk")
	cs.pin("alice", "hooks", "install", "--pin", pinBin)
	cs.commitAll("alice", "a ticket")
	if out, err := commitFile(cs, "alice", "t.go", "Do it\n\nCloses-Pin: 1"); err != nil {
		t.Fatalf("commit: %v\n%s", err, out)
	}
	if st := showJSON(cs, "alice", "1"); st.State != "DONE" {
		t.Fatalf("the only branch is the default branch: %+v", st)
	}
	cs.commitAll("alice", "close it")

	cs.pin("alice", "todo", "1") // reopened on purpose
	for _, abbrev := range []string{"4", "12", "40"} {
		cs.git("alice", "config", "core.abbrev", abbrev)
		cs.pin("alice", "close-merged")
		if st := showJSON(cs, "alice", "1"); st.State != "TODO" {
			t.Fatalf("with core.abbrev=%s the same commit closed a reopened ticket again: %+v", abbrev, st)
		}
	}
	if raw := cs.read("alice", oneTicket(cs, "alice", "on-trunk")); strings.Count(raw, "Closed by commit") != 1 {
		t.Errorf("one closing, one record:\n%s", raw)
	}
}

// What the second review pass on pin #62 found.

func TestTrailerRulesSecondPass(t *testing.T) {
	// an indented line is quoted text to the hook, but a recorded squash
	// message's indented trailer still counts
	resolve := func(n int) (string, error) { return "", errors.New("no ticket") }
	msg := "Add a config example\n\nexample:\n  pin: 13\n  closes-pin: 6\n"
	out, _, err := rewriteTrailers(msg, resolve)
	if err != nil || out != msg {
		t.Errorf("an indented line must not be rewritten or stop the commit: %v\n%s", err, out)
	}
	if refs := draftTrailers(msg); len(refs) != 0 {
		t.Errorf("the hook should see no trailer in quoted text: %+v", refs)
	}
	// git's comment lines are not the subject while the message is a draft;
	// in a recorded message a first line starting with # is the subject
	if refs := draftTrailers("# Please enter the commit message\nFix it\n\nPin: 5\n"); len(refs) != 1 {
		t.Errorf("a comment above the subject must not hide the trailer: %+v", refs)
	}
	if refs := parseTrailers("#12 fix thing\n\nCloses-Pin: 5\n"); len(refs) != 1 || !refs[0].Closes {
		t.Errorf("a recorded subject starting with # is the subject: %+v", refs)
	}
	// a full stop after the reference is punctuation, not part of it
	if refs := parseTrailers("Fix\n\nCloses-Pin: kaaaab.\nPin: 6;\n"); len(refs) != 2 || refs[0].Token != "kaaaab" || refs[1].Token != "6" {
		t.Errorf("trailing punctuation should be dropped: %+v", refs)
	}
}

// A commit closes a ticket once. Not again after the ticket is reopened,
// whether the ticket was already DONE when the commit landed, or the commit
// has since been given a new hash by a rebase. And a single-branch clone of a
// feature branch does not take that branch for the default one.
func TestACommitClosesATicketOnce(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "keys", "local")
	cs.pin("alice", "todo", "done before the commit")
	cs.pin("alice", "todo", "closed, then history rewritten")
	cs.pin("alice", "hooks", "install", "--pin", pinBin)
	cs.commitAll("alice", "tickets")

	cs.pin("alice", "done", "1")
	cs.commitAll("alice", "done by hand")
	if out, err := commitFile(cs, "alice", "a.go", "Cite it anyway\n\nCloses-Pin: 1"); err != nil {
		t.Fatalf("commit: %v\n%s", err, out)
	}
	if raw := cs.read("alice", oneTicket(cs, "alice", "done-before-the-commit")); !strings.Contains(raw, "Closed by commit") {
		t.Fatalf("a commit that cites an already-DONE ticket should still be noted:\n%s", raw)
	}
	cs.commitAll("alice", "note it")
	cs.pin("alice", "todo", "1")
	cs.pin("alice", "close-merged")
	if st := showJSON(cs, "alice", "1"); st.State != "TODO" {
		t.Fatalf("a ticket reopened after the commit must stay open: %+v", st)
	}
	cs.commitAll("alice", "reopen")

	// close ticket 2, then rewrite history so the closer gets a new hash
	commitFile(cs, "alice", "b.go", "Close two\n\nCloses-Pin: 2")
	cs.commitAll("alice", "the closing")
	before := strings.TrimSpace(cs.git("alice", "rev-parse", "HEAD~1"))
	cs.pin("alice", "todo", "2")
	cs.commitAll("alice", "reopen two")
	later() // a replayed commit differs from the original only by its committer time
	cs.git("alice", "rebase", "-q", "--force-rebase", "HEAD~3")
	if after := strings.TrimSpace(cs.git("alice", "rev-parse", "HEAD~2")); after == before {
		t.Fatal("the fixture should have given the closer a new hash")
	}
	cs.pin("alice", "close-merged")
	if st := showJSON(cs, "alice", "2"); st.State != "TODO" {
		t.Fatalf("a rebased copy of the same commit must not close a reopened ticket: %+v", st)
	}

	// a single-branch clone of a feature branch
	top := cs.dir("alice")
	if def := defaultBranchName(top); def != "main" {
		t.Fatalf("the fixture's default branch is main, got %q", def)
	}
	cs.git("alice", "checkout", "-q", "-b", "feature")
	cs.git("alice", "branch", "-D", "main")
	cs.git("alice", "symbolic-ref", "-d", "refs/remotes/origin/HEAD")
	cs.git("alice", "update-ref", "-d", "refs/remotes/origin/main")
	if def := defaultBranchName(top); def != "" {
		t.Fatalf("with a remote and no word from it, the only local branch must not be taken for the default one: %q", def)
	}
}
