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

// Two different tickets that share a key are still an error: only the same
// file name on both sides of the private line is one ticket.
func TestDuplicateKeyUnderDifferentNamesIsStillRefused(t *testing.T) {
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
	other := filepath.Join(cs.dir("alice"), "tasks", "private", key+"-something-else.md")
	if err := os.MkdirAll(filepath.Dir(other), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte(strings.Replace(string(data), "Original", "Something else", -1)), 0644); err != nil {
		t.Fatal(err)
	}
	if out, ok := cs.pinTry("alice", "show", key); ok {
		t.Errorf("two files of different names holding one key must not be guessed between:\n%s", out)
	}
	out, _ = cs.pinTry("alice", "doctor")
	if !strings.Contains(out, "duplicate_key") {
		t.Errorf("doctor should still report duplicate_key:\n%s", out)
	}
}
