package cmd

import (
	"strings"
	"testing"

	"punchlist/config"
)

func loadForTest(t *testing.T, id int) (state, resolution, dupeOf, milestone string) {
	t.Helper()
	path, err := findTaskFile(id)
	if err != nil {
		t.Fatalf("task %d: %v", id, err)
	}
	tk, err := loadTask(path)
	if err != nil {
		t.Fatalf("task %d: %v", id, err)
	}
	return string(tk.State), tk.Resolution, tk.DuplicateOf, tk.Milestone
}

func TestADuplicatePointsAtItsOriginalAndTheOriginalKeepsTheCount(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	for _, title := range []string{"the original", "a copy", "a copy of the copy", "unrelated"} {
		executeCommand("todo", title)
	}
	executeCommand("dupe", "2", "of", "1")
	executeCommand("dupe", "3", "of", "2") // a chain is followed to the original
	executeCommand("dupe", "1", "of", "1") // itself: refused
	executeCommand("dupe", "1", "of", "4") // it has duplicates of its own: refused

	_, _, original, _ := loadForTest(t, 2)
	if original == "" {
		t.Fatal("task 2 has no duplicate_of")
	}
	for _, id := range []int{2, 3} {
		if state, res, of, _ := loadForTest(t, id); state != "NOTDO" || res != "duplicate" || of != original {
			t.Errorf("task %d: %s %s of %q, want NOTDO duplicate of %q", id, state, res, of, original)
		}
	}
	if state, res, of, _ := loadForTest(t, 1); state != "TODO" || res != "" || of != "" {
		t.Errorf("the original changed: %s %s %s", state, res, of)
	}
	out, _ := executeCommand("show", "1")
	if !strings.Contains(out, "Duplicates: 2 (2, 3)") {
		t.Errorf("show does not count the duplicates:\n%s", out)
	}
	// a reopened ticket is no longer a copy
	executeCommand("todo", "3")
	if state, res, of, _ := loadForTest(t, 3); state != "TODO" || res != "" || of != "" {
		t.Errorf("reopened: %s %s %s", state, res, of)
	}
}

func TestAMilestoneIsATargetManyTicketsShare(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	executeCommand("todo", "ship the parser", "pri:p1", "ms:1.5.0")
	executeCommand("todo", "write the docs", "milestone:1.5.0")
	executeCommand("todo", "someday")
	executeCommand("done", "2")
	executeCommand("milestone", "3", "2026-q1")
	executeCommand("milestone", "3", "bad: name") // refused, nothing changes

	for id, want := range map[int]string{1: "1.5.0", 2: "1.5.0", 3: "2026-q1"} {
		if _, _, _, got := loadForTest(t, id); got != want {
			t.Errorf("task %d milestone %q, want %q", id, got, want)
		}
	}
	out, _ := executeCommand("ls", "--milestone", "1.5.0")
	if !strings.Contains(out, "ship the parser P1 ms:1.5.0") || !strings.Contains(out, "write the docs") || strings.Contains(out, "someday") {
		t.Errorf("ls --milestone:\n%s", out)
	}
	counts, err := milestoneCounts()
	if err != nil || len(counts) != 2 {
		t.Fatalf("counts: %+v, %v", counts, err)
	}
	if c := counts[0]; c.Milestone != "1.5.0" || c.Open != 1 || c.Closed != 1 || c.Unscreened != 0 {
		t.Errorf("1.5.0: %+v", c)
	}
	if c := counts[1]; c.Milestone != "2026-q1" || c.Open != 1 || c.Unscreened != 1 {
		t.Errorf("2026-q1: %+v", c)
	}
	executeCommand("milestone", "3", "none")
	if _, _, _, got := loadForTest(t, 3); got != "" {
		t.Errorf("cleared milestone is %q", got)
	}
}

func TestFollowupIsNotADefaultStateAndAScopeCanAddIt(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	executeCommand("todo", "ask about the contract")

	executeCommand("followup", "1") // this scope has no such state: refused
	if state, _, _, _ := loadForTest(t, 1); state != "TODO" {
		t.Fatalf("followup moved the ticket to %s in a scope without the state", state)
	}

	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range cfg.States {
		if st.Name == "FOLLOWUP" {
			t.Fatal("pin init still writes FOLLOWUP")
		}
	}
	cfg.States = append(cfg.States, config.FollowupState())
	if err := config.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	executeCommand("followup", "1")
	if state, _, _, _ := loadForTest(t, 1); state != "FOLLOWUP" {
		t.Fatalf("with the state in the scope's config, followup gave %s", state)
	}
	executeCommand("confirm", "1") // the other spelling is the same state
	if state, _, _, _ := loadForTest(t, 1); state != "FOLLOWUP" {
		t.Fatalf("confirm gave %s", state)
	}
}

func TestWorkIsCheckedBySomeoneOtherThanWhoDidIt(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	t.Setenv("PIN_ACTOR", "skip@mjolnir")
	executeCommand("init")
	executeCommand("todo", "fix the sweep", "pri:p1")
	executeCommand("todo", "a second ticket")
	read := func(id int) (state, assignee, originator, body string) {
		path, err := findTaskFile(id)
		if err != nil {
			t.Fatal(err)
		}
		tk, err := loadTask(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(tk.State), tk.Assignee, tk.Originator, tk.Body
	}
	if _, _, originator, _ := read(1); originator != "skip@mjolnir" {
		t.Fatalf("originator %q", originator)
	}

	executeCommand("fixed", "1") // no VERIFY state in this scope: refused
	if state, _, _, _ := read(1); state != "TODO" {
		t.Fatalf("fixed moved a ticket to %s in a scope without VERIFY", state)
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.States = append(cfg.States, config.VerifyState())
	if err := config.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PIN_ACTOR", "agent:worker@futhark")
	executeCommand("fixed", "1")
	if state, assignee, _, _ := read(1); state != "VERIFY" || assignee != "agent:worker@futhark" {
		t.Fatalf("after fixed: %s, assignee %q", state, assignee)
	}
	executeCommand("verified", "1") // the worker cannot verify their own work
	if state, _, _, _ := read(1); state != "VERIFY" {
		t.Fatalf("the worker verified their own work: %s", state)
	}
	if out, _ := executeCommand("ls", "--to-verify"); strings.Contains(out, "fix the sweep") {
		t.Fatalf("the worker's own ticket is in their queue to verify:\n%s", out)
	}

	t.Setenv("PIN_ACTOR", "skip@mjolnir")
	if out, _ := executeCommand("ls", "--to-verify"); !strings.Contains(out, "fix the sweep") {
		t.Fatalf("the originator does not see the ticket to verify:\n%s", out)
	}
	executeCommand("reopen", "1", "still exits zero on an empty bay")
	if state, assignee, _, body := read(1); state != "TODO" || assignee != "agent:worker@futhark" || !strings.Contains(body, "Sent back from VERIFY: still exits zero on an empty bay") {
		t.Fatalf("after reopen: %s, %q\n%s", state, assignee, body)
	}

	t.Setenv("PIN_ACTOR", "agent:worker@futhark")
	executeCommand("fixed", "1")
	t.Setenv("PIN_ACTOR", "skip@mjolnir")
	executeCommand("verified", "1")
	if state, _, _, body := read(1); state != "DONE" || !strings.Contains(body, "Verified [by skip@mjolnir]") {
		t.Fatalf("after verified: %s\n%s", state, body)
	}

	// the worker may still close their own ticket, and the log says so
	t.Setenv("PIN_ACTOR", "agent:worker@futhark")
	executeCommand("fixed", "2")
	executeCommand("done", "2")
	if state, _, _, body := read(2); state != "DONE" || !strings.Contains(body, "Closed without being verified") {
		t.Fatalf("unverified close: %s\n%s", state, body)
	}
}
