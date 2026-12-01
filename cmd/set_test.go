package cmd

import (
	"path/filepath"
	"strings"
	"testing"
)

// pin #65: several fields land together, with the log lines the single-field
// commands would have written.
func TestSetAppliesEveryField(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.as("alice", "todo", "the ticket", "tags:{old,keep}")
	out := cs.as("alice", "set", "1", "--state", "begun", "--pri", "2", "--due", "2030-01-15",
		"--add-tag", "launch,web", "--rm-tag", "old", "--note", "picked up after the outage")
	for _, want := range []string{"state TODO -> BEGUN", "priority set to 2", "added due date", "tags keep,launch,web", "note added"} {
		if !strings.Contains(out, want) {
			t.Fatalf("the summary names %q:\n%s", want, out)
		}
	}
	shown := cs.pin("alice", "show", "1")
	for _, want := range []string{"State: BEGUN", "Priority: 2", "Assignee: alice@test", "State changed from TODO to BEGUN", "Assigned to alice@test", "priority set to 2", "added due date: 2030-01-15", "picked up after the outage"} {
		if !strings.Contains(shown, want) {
			t.Fatalf("the ticket holds %q:\n%s", want, shown)
		}
	}
	// the events a reader derives are the same as from single commands
	r := eventsJSON(cs, "alice", "--kind", "state,priority,due,assigned,note")
	if r.Count != 5 {
		t.Fatalf("one event per field: %v", kindsOf(r))
	}
	// asking for what is already so changes nothing and logs nothing
	path := filepath.Join("tasks", cs.taskFiles("alice")[0])
	before := cs.read("alice", path)
	if out := cs.as("alice", "set", "1", "--state", "begun", "--pri", "2"); !strings.Contains(out, "unchanged") {
		t.Fatalf("a no-op says so:\n%s", out)
	}
	if cs.read("alice", path) != before {
		t.Fatal("a no-op must not rewrite the ticket")
	}
	cs.as("alice", "set", "1", "--tags", "", "--unassign")
	if shown := cs.pin("alice", "show", "1"); strings.Contains(shown, "Assignee:") || !strings.Contains(shown, "Tags: \n") && !strings.Contains(shown, "Tags: -") && !strings.Contains(shown, "Tags: n/a") {
		t.Fatalf("tags and assignee cleared:\n%s", shown)
	}
}

// pin #65 acceptance 1: one bad field, wherever it stands, and nothing lands.
func TestSetIsAllOrNothing(t *testing.T) {
	bin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init", "--default", "shared")
	cs.as("alice", "todo", "the ticket")
	path := filepath.Join("tasks", cs.taskFiles("alice")[0])
	before := cs.read("alice", path)
	cases := map[string][]string{
		"--state":        {"set", "1", "--pri", "1", "--note", "fine", "--state", "nonsense"},
		"--pri":          {"set", "1", "--state", "begun", "--pri", "99"},
		"--due":          {"set", "1", "--state", "begun", "--due", "the twelfth of never"},
		"--add-tag":      {"set", "1", "--state", "begun", "--add-tag", "two words"},
		"--assign":       {"set", "1", "--state", "begun", "--assign", " "},
		"--note":         {"set", "1", "--state", "begun", "--note", " "},
		"not written":    {"set", "1", "--state", "begun", "--pri", "1", "--note", "token " + fakeGitHub},
		"Nothing to set": {"set", "1"},
	}
	for _, args := range cases {
		out, ok := cs.pinTry("alice", args...)
		if ok {
			t.Errorf("%v must be refused:\n%s", args, out)
		}
		if got := cs.read("alice", path); got != before {
			t.Fatalf("%v changed the ticket although refused", args)
		}
	}
	// the refusal names the field (stderr, so through the built binary)
	_, stderr, err := runSplit(cs, bin, "alice", "set", "1", "--state", "begun", "--pri", "99")
	if err == nil || !strings.Contains(stderr, "Nothing changed: --pri") {
		t.Fatalf("the error names the field: %v\n%s", err, stderr)
	}
	if strings.Contains(stderr, fakeGitHub) {
		t.Fatal("no credential in the output")
	}
}

// A private note rides along, and its preconditions are checked before the
// ticket is touched.
func TestSetPrivateNote(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.as("alice", "todo", "in a scope that does not share")
	path := filepath.Join("tasks", cs.taskFiles("alice")[0])
	before := cs.read("alice", path)
	if out, ok := cs.pinTry("alice", "set", "1", "--state", "begun", "--private-note", "the host is db7"); ok {
		t.Fatalf("a private note needs a sharing scope:\n%s", out)
	}
	if cs.read("alice", path) != before {
		t.Fatal("the state must not change when the private note cannot be written")
	}

	cs2 := newCloneSet(t, "bob")
	cs2.pin("bob", "share", "--init", "--default", "shared")
	cs2.as("bob", "todo", "shared ticket")
	cs2.as("bob", "set", "1", "--pri", "1", "--private-note", "the host is db7")
	shown := cs2.pin("bob", "show", "1")
	if !strings.Contains(shown, "Priority: 1") || !strings.Contains(shown, "the host is db7") {
		t.Fatalf("both landed:\n%s", shown)
	}
	if raw := cs2.read("bob", filepath.Join("tasks", cs2.taskFiles("bob")[0])); strings.Contains(raw, "db7") {
		t.Fatal("the private note is not in the ticket")
	}
}
