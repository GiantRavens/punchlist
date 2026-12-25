package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"punchlist/task"
)

// pin #75: two machines each add a note to one ticket; Syncthing keeps one
// version and sets the other aside. Repair must keep both notes.
func TestResolveSyncKeepsBothNotes(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	executeCommand("todo", "contested task")
	live, _ := findTaskFile(1)
	before, _ := os.ReadFile(live)

	executeCommand("note", "1", "written on the desk")
	theirs, _ := os.ReadFile(live)
	os.WriteFile(live, before, 0o644)
	executeCommand("note", "1", "written on the laptop")
	copyPath := strings.TrimSuffix(live, ".md") + ".sync-conflict-20261217-024836-E6KW2BQ.md"
	os.WriteFile(copyPath, theirs, 0o644)

	executeCommand("resolve", "--sync", "1")

	got, _ := os.ReadFile(live)
	for _, want := range []string{"written on the desk", "written on the laptop"} {
		if strings.Count(string(got), want) != 1 {
			t.Errorf("want %q once:\n%s", want, got)
		}
	}
	if _, err := os.Stat(copyPath); !os.IsNotExist(err) {
		t.Errorf("the copy should have been moved out of tasks/")
	}
	moved, _ := filepath.Glob(filepath.Join(".punchlist", "local", "conflicts", "*"))
	if len(moved) != 1 {
		t.Errorf("the copy must be kept, got %v", moved)
	}
	if _, err := findTaskFile(1); err != nil {
		t.Errorf("the ticket should be usable again: %v", err)
	}
}

// Prose rewritten differently on both sides has no rule; nothing is touched.
func TestResolveSyncLeavesUnsettledProse(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	exitCode = 0
	defer func() { exitCode = 0 }()
	executeCommand("init")
	executeCommand("todo", "contested task")
	live, _ := findTaskFile(1)
	base, _ := os.ReadFile(live)
	ours := string(base) + "\n## Problem\n\none account\n"
	theirs := string(base) + "\n## Problem\n\nanother account\n"
	os.WriteFile(live, []byte(ours), 0o644)
	copyPath := strings.TrimSuffix(live, ".md") + ".sync-conflict-20261217-024836-E6KW2BQ.md"
	os.WriteFile(copyPath, []byte(theirs), 0o644)

	executeCommand("resolve", "--sync")

	got, _ := os.ReadFile(live)
	if string(got) != ours {
		t.Errorf("the ticket changed:\n%s", got)
	}
	if _, err := os.Stat(copyPath); err != nil {
		t.Errorf("the copy must stay: %v", err)
	}
	if exitCode != 1 {
		t.Errorf("exitCode = %d, want 1", exitCode)
	}
}

func TestLsHidesDeferredAndSaysSo(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	executeCommand("todo", "live ticket")
	executeCommand("todo", "parked ticket")
	executeCommand("defer", "2")

	out, _ := executeCommand("ls")
	if strings.Contains(out, "parked ticket") || !strings.Contains(out, "1 deferred not shown") {
		t.Errorf("default ls:\n%s", out)
	}
	for _, args := range [][]string{{"ls", "--deferred"}, {"ls", "defer"}, {"ls", "--json"}} {
		if out, _ := executeCommand(args...); !strings.Contains(out, "parked ticket") {
			t.Errorf("%v should show the parked ticket:\n%s", args, out)
		}
	}
}

func TestReaffirmRestartsStaleClock(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	executeCommand("todo", "old ticket")
	live, _ := findTaskFile(1)
	tk, _ := loadTask(live)
	tk.CreatedAt = time.Now().AddDate(0, 0, -100)
	if _, n := lastStateChange(tk); n != 0 {
		t.Fatalf("reaffirmed = %d before any", n)
	}
	tk.Write(live)

	executeCommand("reaffirm", "1")
	tk, _ = loadTask(live)
	since, n := lastStateChange(tk)
	if n != 1 || time.Since(since) > time.Hour {
		t.Errorf("since %v, reaffirmed %d", since, n)
	}
}

// Found in review: one machine closes the ticket, the other only adds a
// note afterwards. The note must not reopen it.
func TestResolveSyncLaterNoteDoesNotUndoDone(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	executeCommand("todo", "contested task", "pri:3")
	live, _ := findTaskFile(1)
	before, _ := os.ReadFile(live)

	executeCommand("done", "1")
	executeCommand("pri", "1", "1")
	theirs, _ := os.ReadFile(live)
	os.WriteFile(live, before, 0o644)
	time.Sleep(1100 * time.Millisecond)
	executeCommand("note", "1", "written afterwards")
	executeCommand("milestone", "1", "v2")
	copyPath := strings.TrimSuffix(live, ".md") + ".sync-conflict-20261217-024836-E6KW2BQ.md"
	os.WriteFile(copyPath, theirs, 0o644)

	executeCommand("resolve", "--sync")

	tk, err := loadTask(live)
	if err != nil {
		t.Fatal(err)
	}
	if tk.State != task.StateDone || tk.Priority != 1 || tk.Milestone != "v2" || tk.CompletedAt == nil {
		t.Errorf("state %s pri %d milestone %q", tk.State, tk.Priority, tk.Milestone)
	}
}

func TestDeferRecordsReason(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	executeCommand("todo", "park me")
	executeCommand("defer", "1", "waiting for the release")
	path, _ := findTaskFile(1)
	tk, _ := loadTask(path)
	if tk.State != task.StateDefer || !strings.Contains(tk.Body, "Deferred: waiting for the release") {
		t.Errorf("state %s body %s", tk.State, tk.Body)
	}
}

func TestLsHidesClosedAndSaysSo(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	executeCommand("todo", "live ticket")
	executeCommand("todo", "finished ticket")
	executeCommand("todo", "dropped ticket")
	executeCommand("done", "2")
	executeCommand("notdo", "3", "as:not-to-be-fixed")

	out, _ := executeCommand("ls")
	if !strings.Contains(out, "live ticket") || strings.Contains(out, "finished ticket") ||
		strings.Contains(out, "dropped ticket") || !strings.Contains(out, "2 closed not shown (pin ls --all)") {
		t.Errorf("default ls:\n%s", out)
	}
	for _, args := range [][]string{{"ls", "all"}, {"ls", "--all"}, {"ls", "--json"}} {
		out, _ := executeCommand(args...)
		if !strings.Contains(out, "finished ticket") || !strings.Contains(out, "dropped ticket") {
			t.Errorf("%v should show closed tickets:\n%s", args, out)
		}
	}
	if out, _ := executeCommand("ls", "done"); !strings.Contains(out, "finished ticket") || strings.Contains(out, "not shown") {
		t.Errorf("ls done:\n%s", out)
	}
	executeCommand("done", "1")
	if out, _ := executeCommand("ls"); !strings.Contains(out, "No matches") || !strings.Contains(out, "3 closed not shown") {
		t.Errorf("all closed:\n%s", out)
	}
}
