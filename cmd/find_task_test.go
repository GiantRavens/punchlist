package cmd

import (
	"os"
	"path/filepath"
	"punchlist/task"
	"strings"
	"testing"
	"time"
)

// Tasks may live in subfolders of tasks/ (pin ls walks recursively), so by-id
// resolution must agree. Regression tests for the futhark bridge punchlist
// deck failure (2026-07-15): ls listed subfolder tasks that show/note/pri
// could not find.
func TestFindTaskFileInSubfolder(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	executeCommand("todo", "top-level task")

	orig, err := findTaskFile(1)
	if err != nil {
		t.Fatalf("expected task 1 at top level: %v", err)
	}

	// relocate the task into a subfolder, as dedup/recovery stashes do
	sub := filepath.Join("tasks", "_recovery")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(sub, filepath.Base(orig))
	if err := os.Rename(orig, moved); err != nil {
		t.Fatal(err)
	}

	got, err := findTaskFile(1)
	if err != nil {
		t.Fatalf("findTaskFile should resolve tasks in subfolders: %v", err)
	}
	wantAbs, _ := filepath.Abs(moved)
	if got != wantAbs {
		t.Errorf("expected %s, got %s", wantAbs, got)
	}
}

func TestFindTaskFileAmbiguousID(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	executeCommand("todo", "duplicated task")

	orig, err := findTaskFile(1)
	if err != nil {
		t.Fatalf("expected task 1 at top level: %v", err)
	}
	content, err := os.ReadFile(orig)
	if err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join("tasks", "dup")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, filepath.Base(orig)), content, 0o644); err != nil {
		t.Fatal(err)
	}

	_, err = findTaskFile(1)
	if err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("expected ambiguity error when two files share an id, got %v", err)
	}
}

func TestFindTaskFileNotFound(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")

	_, err := findTaskFile(999)
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected not-found error, got %v", err)
	}
}

// failf must record a non-zero exit status (applied by Execute after the
// write-lock post-run) instead of the old print-to-stderr-and-exit-0, which
// made callers like the bridge unable to tell success from failure.
func TestShowMissingTaskRecordsFailure(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")

	exitCode = 0
	defer func() { exitCode = 0 }()
	executeCommand("show", "999")
	if exitCode != 1 {
		t.Errorf("expected exitCode 1 after show of a missing task, got %d", exitCode)
	}
}

// pin #75: a Syncthing conflict copy beside a task means a concurrent write
// lost data. Every by-id command must say so and name the copy.
func TestFindTaskFileNamesSyncConflict(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	executeCommand("todo", "contested task")

	live, err := findTaskFile(1)
	if err != nil {
		t.Fatal(err)
	}
	copyPath := strings.TrimSuffix(live, ".md") + ".sync-conflict-20261217-024836-E6KW2BQ.md"
	data, _ := os.ReadFile(live)
	if err := os.WriteFile(copyPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = findTaskFile(1)
	if err == nil || !strings.Contains(err.Error(), "sync-conflict-20261217-024836-E6KW2BQ") || strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("want an error naming the conflict copy, got %v", err)
	}
}

func TestVerifyNoteWrittenFlagsConflictEvenWhenNotePresent(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	executeCommand("todo", "contested task")
	live, _ := findTaskFile(1)
	tk, _ := loadTask(live)
	addNote(tk, "mine")
	if err := tk.Write(live); err != nil {
		t.Fatal(err)
	}
	if err := verifyNoteWritten(live, "mine"); err != nil {
		t.Fatalf("clean write should verify: %v", err)
	}
	if err := verifyNoteWritten(live, "lost one"); err == nil {
		t.Fatal("a note missing on re-read must fail")
	}
	copyPath := strings.TrimSuffix(live, ".md") + ".sync-conflict-20261217-025525-E6KW2BQ.md"
	os.WriteFile(copyPath, []byte("x"), 0o644)
	if err := verifyNoteWritten(live, "mine"); err == nil || !strings.Contains(err.Error(), "sync-conflict") {
		t.Fatalf("conflict sibling must fail even with our note present, got %v", err)
	}
}

func TestStaleTicketsLimitsAndExemptions(t *testing.T) {
	now := time.Now()
	old := now.AddDate(0, 0, -100)
	past := now.AddDate(0, 0, -3)
	mk := func(id int, st task.State, tags []string, due *time.Time) *task.Task {
		return &task.Task{ID: id, Title: "t", State: st, Tags: tags, Due: due, CreatedAt: old}
	}
	tickets := []*task.Task{
		mk(1, task.StateTodo, nil, nil),
		mk(2, task.StateTodo, []string{"horizon"}, nil),
		mk(3, task.StateTodo, []string{"captain"}, &past),
		mk(4, task.StateDefer, nil, nil),
		{ID: 5, Title: "fresh", State: task.StateTodo, CreatedAt: now},
		mk(6, task.StateDone, nil, nil),
	}
	r := staleTickets(tickets, map[task.State]int{task.StateBegun: 14, task.StateTodo: 60}, now)
	if len(r.Stale) != 2 || r.Stale[0].ID != 3 || len(r.Stale[0].Escalate) != 2 || r.Stale[1].ID != 1 {
		t.Fatalf("stale = %+v", r.Stale)
	}
	if r.Deferred != 1 {
		t.Errorf("deferred = %d, want 1", r.Deferred)
	}
}
