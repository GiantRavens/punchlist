package cmd

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"punchlist/config"
	"punchlist/task"
)

func nextJSON(cs *cloneSet, name string, args ...string) nextReply {
	cs.t.Helper()
	out := cs.pin(name, append([]string{"next", "--json"}, args...)...)
	var r nextReply
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		cs.t.Fatalf("pin next --json: %v\n%s", err, out)
	}
	return r
}

func titleOf(r nextReply) string {
	if r.Task == nil {
		return ""
	}
	return r.Task.Title
}

// The ranking, rule by rule, on tickets built in memory.
func TestRankNextOrder(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	at := func(h int) *time.Time { v := now.Add(time.Duration(h) * time.Hour); return &v }
	mk := func(id int, title string, state task.State, pri int, due *time.Time, deps ...int) *task.Task {
		return &task.Task{ID: id, Title: title, State: state, Priority: pri, Due: due, DepNumbers: deps,
			CreatedAt: now.Add(time.Duration(id) * time.Minute)}
	}
	tickets := []*task.Task{
		mk(1, "old, no priority", task.StateTodo, 0, nil),
		mk(2, "priority 3", task.StateTodo, 3, nil),
		mk(3, "priority 1", task.StateTodo, 1, nil),
		mk(4, "priority 1, due soon", task.StateTodo, 1, at(24)),
		mk(5, "overdue, no priority", task.StateTodo, 0, at(-2)),
		mk(6, "more overdue", task.StateTodo, 0, at(-50)),
		mk(7, "in progress, low", task.StateBegun, 5, nil),
		mk(8, "priority 3, two wait on it", task.StateTodo, 3, nil),
		mk(9, "waits on 8", task.StateTodo, 1, nil, 8),
		mk(10, "also waits on 8", task.StateBlock, 1, nil, 8),
		mk(11, "done", task.StateDone, 1, nil),
		mk(12, "deferred", task.StateDefer, 1, nil),
		mk(13, "someone else's", task.StateTodo, 1, nil),
	}
	tickets[12].Assignee = "bob@test"
	cands, skipped := pickNext(tickets, config.DefaultStateCatalog(), "alice@test", nil, false, false, now)
	var got []string
	for _, c := range cands {
		got = append(got, c.t.Title)
	}
	want := []string{
		"in progress, low",           // 1. in progress first
		"more overdue",               // 2. overdue, most overdue first
		"overdue, no priority",       //
		"priority 1, due soon",       // 3. priority, then 4. a due date before none
		"priority 1",                 //
		"priority 3, two wait on it", // 5. more tickets waiting
		"priority 3",                 //
		"old, no priority",           // no priority after every number
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("order:\n got %v\nwant %v", got, want)
	}
	if skipped.Waiting != 1 || skipped.Held != 1 || skipped.Parked != 2 {
		t.Fatalf("skipped: %+v", skipped)
	}
	// --any brings in the held ticket; --new drops the one in progress
	cands, _ = pickNext(tickets, config.DefaultStateCatalog(), "alice@test", nil, true, true, now)
	if len(cands) != 8 || cands[0].t.Title != "more overdue" {
		t.Fatalf("--any --new: %d candidates, first %q", len(cands), cands[0].t.Title)
	}
	f := factorsOf(nextCandidate{t: tickets[7], waiting: 2}, "alice@test", now)
	if strings.Join(f, "; ") != "priority 3; 2 tickets wait on it" {
		t.Fatalf("factors: %v", f)
	}
}

// pin #22 through the command: the pick, the reason, and what happens as
// tickets are finished.
func TestNextPicksAndExplains(t *testing.T) {
	cs := newCloneSet(t, "alice")
	if r := nextJSON(cs, "alice"); r.Task != nil || !strings.Contains(r.Reason, "no open tickets") || r.Factors == nil {
		t.Fatalf("an empty scope: %+v", r)
	}
	cs.as("alice", "todo", "write the parser", "pri:2")
	cs.as("alice", "todo", "write the docs", "pri:1", "depends:1")
	cs.as("alice", "todo", "tidy the readme")

	r := nextJSON(cs, "alice")
	if titleOf(r) != "write the parser" || r.Ready != 2 || r.Skipped.Waiting != 1 {
		t.Fatalf("the docs wait on the parser, so the parser is next: %+v", r)
	}
	if !strings.Contains(r.Reason, "Priority 2") || !strings.Contains(r.Reason, "1 ticket waits on it") {
		t.Fatalf("reason: %q", r.Reason)
	}
	if r.Task.Path == "" || r.Task.ID != 1 {
		t.Fatalf("task carries the ls fields: %+v", r.Task)
	}

	cs.as("alice", "done", "1")
	if r := nextJSON(cs, "alice"); titleOf(r) != "write the docs" || !strings.Contains(r.Reason, "everything it depends on is done") {
		t.Fatalf("the docs are unblocked and priority 1: %+v", r)
	}
	// a ticket in progress comes before a higher priority not yet started
	cs.as("alice", "begun", "3")
	if r := nextJSON(cs, "alice"); titleOf(r) != "tidy the readme" || !strings.Contains(r.Reason, "Already in progress and yours") {
		t.Fatalf("finish what is started: %+v", r)
	}
	if r := nextJSON(cs, "alice", "--new"); titleOf(r) != "write the docs" {
		t.Fatalf("--new passes over work in progress: %+v", r)
	}
	// someone else's work in progress is theirs
	cs.as("alice", "assign", "3", "bob@test")
	if r := nextJSON(cs, "alice"); titleOf(r) != "write the docs" || r.Skipped.Held != 1 {
		t.Fatalf("a ticket bob holds is not alice's next: %+v", r)
	}
	if r := nextJSON(cs, "alice", "--any"); titleOf(r) != "tidy the readme" || !strings.Contains(r.Reason, "held by bob@test") {
		t.Fatalf("--any: %+v", r)
	}
	// tags
	cs.as("alice", "tag", "2", "docs")
	if r := nextJSON(cs, "alice", "--tag", "docs"); titleOf(r) != "write the docs" {
		t.Fatalf("--tag: %+v", r)
	}
	if r := nextJSON(cs, "alice", "--tag", "nothing-has-this"); r.Task != nil || r.Skipped.Filtered == 0 {
		t.Fatalf("--tag with no match: %+v", r)
	}

	text := cs.pin("alice", "next")
	if !strings.Contains(text, "Next: #2") || !strings.Contains(text, "Why:") {
		t.Fatalf("text output:\n%s", text)
	}
	// nothing ready: exit 0, and the reason says what is in the way
	cs.as("alice", "block", "2")
	out, ok := cs.pinTry("alice", "next")
	if !ok || !strings.Contains(out, "Nothing is ready") || !strings.Contains(out, "assigned to someone else") {
		t.Fatalf("nothing ready is an answer, not an error:\n%s", out)
	}
}

// --begin claims the pick, and a second ask gets a different ticket.
func TestNextBeginClaims(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.as("alice", "todo", "first job", "pri:1")
	cs.as("alice", "todo", "second job", "pri:2")

	r := nextJSON(cs, "alice", "--begin")
	if titleOf(r) != "first job" || !r.Begun || r.Task.State != task.StateBegun || r.Task.Assignee != "alice@test" {
		t.Fatalf("--begin starts and claims the pick: %+v", r.Task)
	}
	shown := cs.pin("alice", "show", "1")
	if !strings.Contains(shown, "State changed from TODO to BEGUN") || !strings.Contains(shown, "Assigned to alice@test") {
		t.Fatalf("the change is in the log:\n%s", shown)
	}
	// asking again gives the same ticket back and changes nothing
	if r := nextJSON(cs, "alice", "--begin"); titleOf(r) != "first job" || r.Begun {
		t.Fatalf("a ticket already mine and in progress is returned as it is: %+v", r)
	}
	// another agent gets the other one
	t.Setenv("PIN_ACTOR", "bob@test")
	if r := nextJSON(cs, "alice", "--begin"); titleOf(r) != "second job" || r.Task.Assignee != "bob@test" {
		t.Fatalf("bob gets a different ticket: %+v", r.Task)
	}
	if r := nextJSON(cs, "alice", "--begin"); titleOf(r) != "second job" {
		t.Fatalf("bob's own ticket in progress: %+v", r.Task)
	}
}

// Many agents asking at once, each a separate process: no ticket is handed
// out twice.
func TestNextBeginUnderContention(t *testing.T) {
	bin := buildPin(t)
	cs := newCloneSet(t, "alice")
	const n = 6
	for i := 0; i < n; i++ {
		cs.as("alice", "todo", "job "+itoa(i))
	}
	picked := make([]string, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c := pinProcess(bin, cs, "alice", "agent"+itoa(i)+"@test", "next", "--begin", "--new", "--json")
			out, err := c.Output()
			if err != nil {
				picked[i] = "error: " + err.Error()
				return
			}
			var r nextReply
			if json.Unmarshal(out, &r) == nil && r.Task != nil {
				picked[i] = r.Task.Title
			}
		}(i)
	}
	wg.Wait()
	seen := map[string]bool{}
	for i, title := range picked {
		if title == "" || strings.HasPrefix(title, "error") {
			t.Fatalf("agent %d got no ticket: %q (all: %v)", i, title, picked)
		}
		if seen[title] {
			t.Fatalf("a ticket was handed out twice: %v", picked)
		}
		seen[title] = true
	}
}
