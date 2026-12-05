package cmd

import (
	"os"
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

// Review of pin #65, a test per finding.
func TestSetReviewFindings(t *testing.T) {
	bin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init", "--default", "shared")
	cs.as("alice", "todo", "the ticket")
	path := filepath.Join("tasks", cs.taskFiles("alice")[0])

	// 1: a value the flag parser used to reject is never echoed
	for _, args := range [][]string{
		{"set", "1", "--tags", fakeGitHub + "\""},
		{"set", "1", "--add-tag", fakeGitHub + "\""},
		{"set", "1", "--nonsense-flag", fakeGitHub},
	} {
		stdout, stderr, err := runSplit(cs, bin, "alice", args...)
		if err == nil || strings.Contains(stdout+stderr, fakeGitHub) {
			t.Fatalf("%v: refused without repeating the value (err %v):\n%s%s", args[:3], err, stdout, stderr)
		}
	}

	// 2: --state begun on a ticket someone else has in progress claims it,
	// in the file and not only in the notice
	actAs(cs, "alice", "bob@test", "begun", "1")
	out := actAs(cs, "alice", "alice@test", "set", "1", "--state", "begun")
	if !strings.Contains(out, "assigned to alice@test") || !strings.Contains(cs.read("alice", path), "assignee: alice@test") {
		t.Fatalf("the claim is written:\n%s\n%s", out, cs.read("alice", path))
	}

	// 4: a state already there under another of its names is no change
	cs.as("alice", "followup", "1")
	before := cs.read("alice", path)
	if out := cs.as("alice", "set", "1", "--state", "followup"); !strings.Contains(out, "unchanged") || cs.read("alice", path) != before {
		t.Fatalf("FOLLOWUP and CONFIRM are one state:\n%s", out)
	}

	// 5: --assign checks what pin assign checks
	for _, who := range []string{"1", "@x"} {
		if out, ok := cs.pinTry("alice", "set", "1", "--assign", who); ok {
			t.Fatalf("--assign %s must be refused:\n%s", who, out)
		}
	}
	// 6: pin pri has the range create and set have
	if out, ok := cs.pinTry("alice", "pri", "1", "99"); ok {
		t.Fatalf("pin pri 99 must be refused:\n%s", out)
	}

	// 3: a private note that cannot be written stops the ticket change too
	cs.as("alice", "set", "1", "--private-note", "first")
	notes := filepath.Join(cs.dir("alice"), "tasks", "private", "notes")
	if err := os.Chmod(notes, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(notes, 0755)
	before = cs.read("alice", path)
	if out, ok := cs.pinTry("alice", "set", "1", "--state", "done", "--pri", "3", "--private-note", "second"); ok {
		t.Fatalf("the unwritable note fails the command:\n%s", out)
	}
	if cs.read("alice", path) != before {
		t.Fatal("the ticket changed although the private note could not be written")
	}
}
