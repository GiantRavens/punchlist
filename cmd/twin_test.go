package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// pin #72: a ticket made private on a branch, then a checkout of main. git
// puts the tracked copy back beside the ignored private one. That is one
// ticket in two places, and pin must go on working: it uses the private
// copy, lists the ticket once, and doctor says what happened.
func TestPrivateOnABranchThenCheckoutMain(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init")
	out := cs.pin("alice", "todo", "--shared", "Shared one")
	key := ""
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "Key: ") {
			key = strings.TrimSpace(strings.TrimPrefix(line, "Key: "))
		}
	}
	cs.pin("alice", "todo", "--shared", "Another")
	cs.commitAll("alice", "tickets")
	cs.git("alice", "checkout", "-b", "feat")
	cs.pin("alice", "private", "1")
	cs.commitAll("alice", "make it private")
	cs.git("alice", "checkout", "main")

	name := key + "-shared-one.md"
	shared := filepath.Join(cs.dir("alice"), "tasks", name)
	private := filepath.Join(cs.dir("alice"), "tasks", "private", name)
	for _, p := range []string{shared, private} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("the premise: both copies exist after the checkout: %v", err)
		}
	}
	before, _ := os.ReadFile(shared)

	// by number and by key, reads and writes go to the private copy
	for _, ref := range []string{"1", key} {
		var shown struct{ Title, Visibility string }
		if err := json.Unmarshal([]byte(cs.pin("alice", "show", ref, "--json")), &shown); err != nil {
			t.Fatal(err)
		}
		if shown.Title != "Shared one" || shown.Visibility != "private" {
			t.Errorf("pin show %s: want the private copy, got %+v", ref, shown)
		}
		cs.pin("alice", "note", ref, "written on main via "+ref)
	}
	after, _ := os.ReadFile(shared)
	if string(after) != string(before) {
		t.Error("the tracked copy must be left alone: a note written here would travel")
	}
	text, _ := os.ReadFile(private)
	if !strings.Contains(string(text), "written on main via 1") || !strings.Contains(string(text), "written on main via "+key) {
		t.Errorf("both notes belong in the private copy:\n%s", text)
	}

	// listed once
	var listed []struct{ Key, Visibility string }
	if err := json.Unmarshal([]byte(cs.pin("alice", "ls", "--json")), &listed); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, l := range listed {
		if l.Key == key {
			n++
			if l.Visibility != "private" {
				t.Errorf("the one row is the private copy, got %q", l.Visibility)
			}
		}
	}
	if n != 1 || len(listed) != 2 {
		t.Errorf("want 2 tickets with %s once, got %d rows, %d of that key", key, len(listed), n)
	}
	if out := cs.pin("alice", "search", "Shared"); strings.Count(out, "Shared one") != 1 {
		t.Errorf("pin search lists it once:\n%s", out)
	}

	// doctor: one warning that says what this is, and no duplicate errors
	out, _ = cs.pinTry("alice", "doctor", "--json")
	var report doctorReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(report.Findings) != 1 || report.Findings[0].Check != "shared_and_private" || report.Findings[0].Severity != "warning" {
		t.Fatalf("want one shared_and_private warning, got %+v", report.Findings)
	}
	if !strings.Contains(report.Findings[0].Detail, "git rm") {
		t.Errorf("the finding should name the way out: %s", report.Findings[0].Detail)
	}

	// the way out it names works
	cs.git("alice", "rm", "-q", filepath.Join("tasks", name))
	cs.commitAll("alice", "private here too")
	if out, ok := cs.pinTry("alice", "doctor"); !ok {
		t.Errorf("after git rm, doctor is clean:\n%s", out)
	}
}

// Two files on the same side of the private line holding one key are two
// tickets with a duplicated key, as before: only one copy on each side is a
// twin.
func TestDuplicateKeyOnOneSideIsStillRefused(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init")
	out := cs.pin("alice", "todo", "--shared", "Original")
	key := ""
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "Key: ") {
			key = strings.TrimSpace(strings.TrimPrefix(line, "Key: "))
		}
	}
	src := filepath.Join(cs.dir("alice"), "tasks", key+"-original.md")
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(cs.dir("alice"), "tasks", key+"-something-else.md")
	if err := os.WriteFile(other, []byte(strings.Replace(string(data), "Original", "Something else", -1)), 0644); err != nil {
		t.Fatal(err)
	}
	resetKeyScanCache()
	if out, ok := cs.pinTry("alice", "show", key); ok {
		t.Errorf("two shared files holding one key must not be guessed between:\n%s", out)
	}
	out, _ = cs.pinTry("alice", "doctor")
	if !strings.Contains(out, "duplicate_key") {
		t.Errorf("doctor should still report duplicate_key:\n%s", out)
	}
}

// twinScope is the standing case for the review's findings: a sharing scope
// with three shared tickets, the first made private on branch feat, and main
// checked out again. It returns the first ticket's key.
func twinScope(t *testing.T) (*cloneSet, string) {
	t.Helper()
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init")
	key := ""
	for i, title := range []string{"alpha ticket", "beta ticket", "gamma ticket"} {
		out := cs.pin("alice", "todo", "--shared", title)
		if i == 0 {
			for _, line := range strings.Split(out, "\n") {
				if strings.HasPrefix(line, "Key: ") {
					key = strings.TrimSpace(strings.TrimPrefix(line, "Key: "))
				}
			}
		}
	}
	cs.commitAll("alice", "tickets")
	cs.git("alice", "checkout", "-b", "feat")
	cs.pin("alice", "private", "1")
	cs.commitAll("alice", "make it private")
	cs.git("alice", "checkout", "main")
	return cs, key
}

func doctorChecks(t *testing.T, cs *cloneSet) []string {
	t.Helper()
	out, _ := cs.pinTry("alice", "doctor", "--json")
	var report doctorReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var checks []string
	for _, f := range report.Findings {
		checks = append(checks, f.Check)
	}
	return checks
}

// Review finding 1: a retitle renames the private copy's file. The two
// copies are still one ticket: identity is the key, not the file name.
func TestTwinSurvivesARetitleOfThePrivateCopy(t *testing.T) {
	cs, key := twinScope(t)
	cs.pin("alice", "retitle", "1", "alpha renamed")
	if _, err := os.Stat(filepath.Join(cs.dir("alice"), "tasks", "private", key+"-alpha-renamed.md")); err != nil {
		t.Fatalf("the premise: the private file was renamed: %v", err)
	}
	for _, ref := range []string{"1", key, key[:4]} {
		out, ok := cs.pinTry("alice", "show", ref)
		if !ok || !strings.Contains(out, "alpha renamed") {
			t.Errorf("pin show %s after the retitle:\n%s", ref, out)
		}
	}
	cs.pin("alice", "note", "1", "still one ticket")
	if n := strings.Count(cs.pin("alice", "ls"), "alpha"); n != 1 {
		t.Errorf("listed %d times, want once:\n%s", n, cs.pin("alice", "ls"))
	}
	if got := doctorChecks(t, cs); len(got) != 1 || got[0] != "shared_and_private" {
		t.Errorf("doctor: want one shared_and_private, got %v", got)
	}
}

// Review finding 2: Closes-Pin names the ticket by key and must close it.
func TestClosesPinClosesATwin(t *testing.T) {
	cs, key := twinScope(t)
	found, msg, err := closeCitedIn(t, cs, key)
	if err != nil || !found {
		t.Fatalf("Closes-Pin: %s was not closed: found=%v %v %s", key, found, err, msg)
	}
	out := cs.pin("alice", "show", key)
	if !strings.Contains(out, "State: DONE") || !strings.Contains(out, "Visibility: private") {
		t.Errorf("the private copy should be DONE:\n%s", out)
	}
}

func closeCitedIn(t *testing.T, cs *cloneSet, token string) (bool, string, error) {
	t.Helper()
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	if err := os.Chdir(cs.dir("alice")); err != nil {
		t.Fatal(err)
	}
	resetKeyScanCache()
	return closeCited(token, commitRecord{Hash: strings.Repeat("a", 40), Authored: "2026-12-01T12:00:00-06:00"})
}

// Review finding 3: a different ticket, an unparseable file or a folder that
// happens to share the name hides nothing and is never written to.
func TestSameNameIsNotATwinWithoutTheSameIdentity(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init")
	out := cs.pin("alice", "todo", "--shared", "The real one")
	key := ""
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "Key: ") {
			key = strings.TrimSpace(strings.TrimPrefix(line, "Key: "))
		}
	}
	name := key + "-the-real-one.md"
	private := filepath.Join(cs.dir("alice"), "tasks", "private", name)
	if err := os.MkdirAll(filepath.Dir(private), 0755); err != nil {
		t.Fatal(err)
	}
	check := func(what string) {
		t.Helper()
		resetKeyScanCache()
		if got := cs.pin("alice", "show", key); !strings.Contains(got, "The real one") || !strings.Contains(got, "Visibility: shared") {
			t.Errorf("%s: the real ticket must still answer to its key:\n%s", what, got)
		}
		if got := cs.pin("alice", "ls"); !strings.Contains(got, "The real one") {
			t.Errorf("%s: the real ticket must still be listed:\n%s", what, got)
		}
	}
	if err := os.WriteFile(private, []byte("garbage\n"), 0644); err != nil {
		t.Fatal(err)
	}
	check("an unparseable file of the same name")
	cs.pin("alice", "note", key, "to the real one")
	if data, _ := os.ReadFile(private); string(data) != "garbage\n" {
		t.Errorf("the note was written into the other file:\n%s", data)
	}
	os.Remove(private)
	if err := os.Mkdir(private, 0755); err != nil {
		t.Fatal(err)
	}
	check("a folder of the same name")
}

// Review finding 5: a scope that does not share has no private side.
func TestNoTwinsInAScopeThatDoesNotShare(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "todo", "One")
	dir := filepath.Join(cs.dir("alice"), "tasks")
	files := cs.taskFiles("alice")
	data, err := os.ReadFile(filepath.Join(dir, files[0]))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "private"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "private", files[0]), data, 0644); err != nil {
		t.Fatal(err)
	}
	if out, ok := cs.pinTry("alice", "note", "1", "x"); ok {
		t.Errorf("two copies in a scope that does not share is a duplicate, not a twin:\n%s", out)
	}
}

// Review finding 4: deleting the twin says the tracked copy remains.
func TestDeletingATwinWarnsAboutTheTrackedCopy(t *testing.T) {
	bin := buildPin(t)
	cs, key := twinScope(t)
	_, stderr, err := runSplit(cs, bin, "alice", "del", "1")
	if err != nil || !strings.Contains(stderr, "still tracked on this branch") || !strings.Contains(stderr, key) {
		t.Errorf("pin del of the private copy should warn that the tracked one remains: %v\n%s", err, stderr)
	}
}

// Review findings 8, 9 and 11: a prefix resolves; doctor --fix leaves the
// tracked copy alone; pin keys counts the ticket once.
func TestTwinIsCountedOnceEverywhere(t *testing.T) {
	cs, key := twinScope(t)
	shared := filepath.Join(cs.dir("alice"), "tasks", key+"-alpha-ticket.md")

	if out, ok := cs.pinTry("alice", "show", key[:4]); !ok || !strings.Contains(out, "alpha ticket") {
		t.Errorf("a key prefix should resolve:\n%s", out)
	}
	if out := cs.pin("alice", "keys"); !strings.Contains(out, "3 of 3") {
		t.Errorf("pin keys should count three tickets:\n%s", out)
	}

	// a mechanically fixable flaw in the tracked copy stays as git has it
	data, _ := os.ReadFile(shared)
	loose := strings.Replace(string(data), "## Log\n\n- ", "## Log\n\n- extra entry one\n\n- ", 1)
	if err := os.WriteFile(shared, []byte(loose), 0644); err != nil {
		t.Fatal(err)
	}
	cs.pinTry("alice", "doctor", "--fix")
	if after, _ := os.ReadFile(shared); string(after) != loose {
		t.Error("pin doctor --fix rewrote the tracked copy of a ticket that is private here")
	}
}

// Review finding 6: a ticket that depends on another is listed once as its
// dependent when it is in two places.
func TestTwinDependentIsListedOnce(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init")
	cs.pin("alice", "todo", "--shared", "the base")
	cs.pin("alice", "todo", "--shared", "needs the base", "depends:1")
	cs.commitAll("alice", "tickets")
	cs.git("alice", "checkout", "-b", "feat")
	cs.pin("alice", "private", "2")
	cs.commitAll("alice", "private")
	cs.git("alice", "checkout", "main")
	out := cs.pin("alice", "deps", "1")
	if n := strings.Count(out, "needs the base"); n != 1 {
		t.Errorf("the dependent is listed %d times, want once:\n%s", n, out)
	}
}

// Review finding 7: pin share on a twin says what is in the way and why.
func TestShareOnATwinNamesTheTrackedCopy(t *testing.T) {
	bin := buildPin(t)
	cs, _ := twinScope(t)
	_, out, err := runSplit(cs, bin, "alice", "share", "1")
	if ok := err == nil; ok || !strings.Contains(out, "already in tasks/ on this branch") || !strings.Contains(out, "shared_and_private") {
		t.Errorf("pin share on a twin should explain itself:\n%s", out)
	}
}

// Review finding 10: a twin whose copies sit in different subfolders is
// still one ticket in every list.
func TestTwinAcrossSubfoldersIsListedOnce(t *testing.T) {
	cs, key := twinScope(t)
	name := key + "-alpha-ticket.md"
	sub := filepath.Join(cs.dir("alice"), "tasks", "private", "sub")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(cs.dir("alice"), "tasks", "private", name), filepath.Join(sub, name)); err != nil {
		t.Fatal(err)
	}
	resetKeyScanCache()
	if n := strings.Count(cs.pin("alice", "ls"), "alpha ticket"); n != 1 {
		t.Errorf("listed %d times, want once:\n%s", n, cs.pin("alice", "ls"))
	}
}
