package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func eventsJSON(cs *cloneSet, name string, args ...string) eventsReply {
	cs.t.Helper()
	out := cs.pin(name, append([]string{"events", "--json"}, args...)...)
	var r eventsReply
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		cs.t.Fatalf("pin events --json: %v\n%s", err, out)
	}
	if r.Count != len(r.Events) {
		cs.t.Fatalf("count %d does not match %d events", r.Count, len(r.Events))
	}
	return r
}

// kindsOf is "kind#id" for each event, in order.
func kindsOf(r eventsReply) []string {
	var out []string
	for _, ev := range r.Events {
		out = append(out, ev.Kind+"#"+itoa(ev.ID))
	}
	return out
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func hasEvent(r eventsReply, kind string, id int) *event {
	for i, ev := range r.Events {
		if ev.Kind == kind && ev.ID == id {
			return &r.Events[i]
		}
	}
	return nil
}

func TestClassifyLogLines(t *testing.T) {
	cases := []struct{ msg, kind, from, to string }{
		{"Created task", "created", "", ""},
		{"State changed from TODO to BEGUN", "state", "TODO", "BEGUN"},
		{"Priority changed from 3 to 1", "priority", "3", "1"},
		{"Assigned to alice@test", "assigned", "", "alice@test"},
		{"Assigned to bob@test (was alice@test)", "assigned", "alice@test", "bob@test"},
		{"Assignee cleared (was bob@test)", "assigned", "bob@test", ""},
		{"added due date: 2026-12-05T00:00:00Z", "due", "", ""},
		{"due date changed to: 2026-12-05T00:00:00Z", "due", "", ""},
		{"Shared: moved out of private", "shared", "", ""},
		{"Made private: moved out of the shared folder", "shared", "", ""},
		{"Closed by commit 0123456789ab (Closes-Pin, authored 2026-12-01T00:00:00Z)", "closed", "", ""},
		{"Merge: state DONE (set by a@b) overruled by BEGUN", "merge", "", ""},
		{"priority set to 2", "priority", "", "2"},
		{"priority cleared (was 2)", "priority", "2", ""},
		{"removed due date", "due", "", ""},
		{"renumbered id from 3 to 9 (collision)", "log", "", ""},
		{"State changed from TODO to BEGUN and then some", "log", "", ""},
	}
	for _, c := range cases {
		kind, from, to := classify(c.msg)
		if kind != c.kind || from != c.from || to != c.to {
			t.Errorf("classify(%q) = %s %q %q, want %s %q %q", c.msg, kind, from, to, c.kind, c.from, c.to)
		}
	}
}

func TestParseSince(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 30, 0, 0, time.FixedZone("x", -6*3600))
	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, now.Location()) }
	good := map[string]time.Time{
		"90m":                  now.Add(-90 * time.Minute),
		"36h":                  now.Add(-36 * time.Hour),
		"3d":                   now.AddDate(0, 0, -3),
		"2w":                   now.AddDate(0, 0, -14),
		" 2 W ":                now.AddDate(0, 0, -14),
		"today":                day(1),
		"Yesterday":            time.Date(2026, 11, 30, 0, 0, 0, 0, now.Location()),
		"2026-12-01":           day(1),
		"2026-12-01 09:15":     time.Date(2026, 12, 1, 9, 15, 0, 0, now.Location()),
		"2026-12-01T09:15:00Z": time.Date(2026, 12, 1, 9, 15, 0, 0, time.UTC),
	}
	for in, want := range good {
		got, err := parseSince(in, now)
		if err != nil || !got.Equal(want) {
			t.Errorf("parseSince(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "soon", "ORIG_HEAD", "-3d", "3", "99999999999999999999d", "3y", "100000w", "999999d"} {
		if _, err := parseSince(bad, now); err == nil {
			t.Errorf("parseSince(%q) should be an error", bad)
		}
	}
}

// One scope, by the clock: each write shows up once, with its kind, its
// actor and its two values, oldest first.
func TestEventsByTheClock(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.as("alice", "todo", "first thing", "pri:3")
	cs.as("alice", "todo", "second thing", "depends:1")
	cs.as("alice", "begun", "1")
	cs.as("alice", "pri", "1", "1")
	cs.as("alice", "note", "1", "halfway there\n- with a bullet under it")
	cs.as("alice", "tag", "2", "ui")

	r := eventsJSON(cs, "alice")
	if r.Since == nil || time.Since(*r.Since) < 23*time.Hour {
		t.Fatalf("the default window is 24h, got %v", r.Since)
	}
	want := map[string]bool{"created#1": true, "created#2": true, "state#1": true, "assigned#1": true, "priority#1": true, "note#1": true}
	for _, k := range kindsOf(r) {
		delete(want, k)
	}
	if len(want) != 0 {
		t.Fatalf("missing events %v in %v", want, kindsOf(r))
	}
	st := hasEvent(r, "state", 1)
	if st.From != "TODO" || st.To != "BEGUN" || st.Actor != "alice@test" || st.State != "BEGUN" {
		t.Fatalf("state event: %+v", st)
	}
	if n := hasEvent(r, "note", 1); !strings.Contains(n.Message, "with a bullet under it") {
		t.Fatalf("a note keeps all its lines: %q", n.Message)
	}
	// ticket 2 has a created line, so its tag change is not reported as an
	// unexplained edit on top of it
	if hasEvent(r, "edited", 2) != nil {
		t.Fatalf("a ticket with events in the window is not also 'edited': %v", kindsOf(r))
	}
	for i := 1; i < len(r.Events); i++ {
		if r.Events[i].Time.Before(r.Events[i-1].Time) {
			t.Fatalf("events are not oldest first: %v", kindsOf(r))
		}
	}

	// filters
	if got := kindsOf(eventsJSON(cs, "alice", "--kind", "state,priority")); len(got) != 2 {
		t.Fatalf("--kind: %v", got)
	}
	// a note carries no author, so --others cannot call it mine and keeps it
	if got := eventsJSON(cs, "alice", "--others"); got.Count != 1 || got.Events[0].Kind != "note" {
		t.Fatalf("--others leaves out what I am known to have done: %v", kindsOf(got))
	}
	if got := eventsJSON(cs, "alice", "--others", "--kind", "state"); got.Count != 0 || got.Events == nil {
		t.Fatalf("an empty list is [], got %+v", got)
	}
	if got := eventsJSON(cs, "alice", "--by", "alice"); got.Count != r.Count-1 { // the note carries no actor
		t.Fatalf("--by alice: %d of %d", got.Count, r.Count)
	}
	if got := eventsJSON(cs, "alice", "--mine"); hasEvent(got, "created", 2) != nil || hasEvent(got, "state", 1) == nil {
		t.Fatalf("--mine: %v", kindsOf(got))
	}
	if got := eventsJSON(cs, "alice", "--limit", "2"); got.Count != 2 || got.Events[1].Kind != r.Events[len(r.Events)-1].Kind {
		t.Fatalf("--limit keeps the newest: %v", kindsOf(got))
	}
	if _, ok := cs.pinTry("alice", "events", "--kind", "nonsense"); ok {
		t.Fatal("an unknown kind is an error")
	}
	if _, ok := cs.pinTry("alice", "events", "--since", "whenever"); ok {
		t.Fatal("an unreadable --since is an error")
	}

	// the text form: one line per event, a count on top
	text := cs.pin("alice", "events")
	if !strings.Contains(text, "TODO -> BEGUN") || !strings.Contains(text, "[alice@test]") || !strings.Contains(text, "first thing") {
		t.Fatalf("text output:\n%s", text)
	}
}

// Old entries are outside the window; an old ticket changed with no log line
// is reported as edited, at its updated_at.
func TestEventsWindowAndUnexplainedEdit(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.as("alice", "todo", "an old ticket")
	path := filepath.Join(cs.dir("alice"), oneTicket(cs, "alice", "an-old-ticket"))
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// age the whole ticket by rewriting its stamps to last year
	year := time.Now().UTC().Format("2006")
	aged := strings.ReplaceAll(string(raw), year+"-", "2020-")
	if err := os.WriteFile(path, []byte(aged), 0644); err != nil {
		t.Fatal(err)
	}
	if r := eventsJSON(cs, "alice"); r.Count != 0 {
		t.Fatalf("nothing happened in the last day: %v", kindsOf(r))
	}
	if r := eventsJSON(cs, "alice", "--since", "2019-01-01"); hasEvent(r, "created", 1) == nil {
		t.Fatalf("a wide window reaches the old line: %v", kindsOf(r))
	}
	if out := cs.pin("alice", "events"); !strings.Contains(out, "No events since") {
		t.Fatalf("empty text output:\n%s", out)
	}
	cs.as("alice", "tag", "1", "ui") // touches updated_at, writes no log line
	r := eventsJSON(cs, "alice")
	if ev := hasEvent(r, "edited", 1); ev == nil || r.Count != 1 {
		t.Fatalf("a tag change is an unexplained edit: %v", kindsOf(r))
	}
}

// A ticket becomes ready when the last thing it waited on is finished: that
// is an event on the waiting ticket, stamped with the finish.
func TestEventsUnblocked(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.as("alice", "todo", "lay the foundation")
	cs.as("alice", "todo", "pour the slab")
	cs.as("alice", "todo", "raise the walls", "depends:1", "depends:2")
	cs.as("alice", "done", "1")
	if r := eventsJSON(cs, "alice"); hasEvent(r, "unblocked", 3) != nil {
		t.Fatalf("ticket 3 still waits on 2: %v", kindsOf(r))
	}
	cs.as("alice", "done", "2")
	r := eventsJSON(cs, "alice")
	ev := hasEvent(r, "unblocked", 3)
	if ev == nil || !strings.Contains(ev.Message, "#2") {
		t.Fatalf("ticket 3 is unblocked by 2: %v %+v", kindsOf(r), ev)
	}
	// reopened: no longer done, so nothing is unblocked by it
	cs.as("alice", "todo", "2")
	if r := eventsJSON(cs, "alice"); hasEvent(r, "unblocked", 3) != nil {
		t.Fatalf("a reopened dependency unblocks nothing: %v", kindsOf(r))
	}
}

// After a pull: --rev ORIG_HEAD lists what the pull brought, including
// changes written before the reader's own last look, and leaves out what was
// already here.
func TestEventsSinceACommitAfterAPull(t *testing.T) {
	cs := newCloneSet(t, "alice", "bob")
	cs.pin("alice", "share", "--init", "--default", "shared")
	cs.as("alice", "todo", "ship the parser")
	cs.as("alice", "todo", "write the docs")
	cs.commitAll("alice", "two tickets")
	cs.push("alice")
	if _, err := cs.pullMerge("bob"); err != nil {
		t.Fatal(err)
	}
	cs.as("bob", "todo", "--private", "bob's own errand")

	// alice works; bob pulls later
	cs.as("alice", "begun", "1")
	cs.as("alice", "note", "1", "tokenizer done")
	cs.as("alice", "todo", "add a fuzz test")
	cs.git("alice", "rm", "-q", "--cached", "-r", "--ignore-unmatch", "nothing-here")
	docs := filepath.Join(cs.dir("alice"), oneTicket(cs, "alice", "write-the-docs"))
	if err := os.Remove(docs); err != nil {
		t.Fatal(err)
	}
	cs.commitAll("alice", "progress")
	cs.push("alice")
	if _, err := cs.pullMerge("bob"); err != nil {
		t.Fatal(err)
	}

	r := eventsJSON(cs, "bob", "--rev", "ORIG_HEAD")
	if r.Since != nil || r.Rev != "ORIG_HEAD" {
		t.Fatalf("--rev alone sets no clock bound: %+v", r)
	}
	got := map[string]int{}
	for _, ev := range r.Events {
		got[ev.Kind+":"+ev.Title]++
	}
	want := map[string]int{
		"state:ship the parser":    1,
		"assigned:ship the parser": 1,
		"note:ship the parser":     1,
		"created:add a fuzz test":  1,
		"removed:write the docs":   1,
	}
	for k, n := range want {
		if got[k] != n {
			t.Errorf("want %d of %q, got %d (all: %v)", n, k, got[k], got)
		}
	}
	if len(r.Events) != len(want) {
		t.Errorf("want exactly %d events, got %v", len(want), got)
	}
	for _, ev := range r.Events {
		if strings.Contains(ev.Title, "errand") {
			t.Fatalf("a private ticket has no place in --rev: %+v", ev)
		}
	}
	// by the clock the private ticket is there
	if c := eventsJSON(cs, "bob"); hasEvent(c, "created", 3) == nil && !strings.Contains(strings.Join(kindsOf(c), " "), "created") {
		t.Fatalf("the clock view includes private tickets: %v", kindsOf(c))
	}
	// both bounds must hold: nothing the pull brought is in the future
	if both := eventsJSON(cs, "bob", "--rev", "ORIG_HEAD", "--since", "2100-01-01"); both.Count != 0 {
		t.Fatalf("with both bounds, both must hold: %v", kindsOf(both))
	}
	if both := eventsJSON(cs, "bob", "--rev", "ORIG_HEAD", "--since", "1d"); both.Count != len(want) {
		t.Fatalf("a wide clock bound changes nothing: %v", kindsOf(both))
	}

	if _, ok := cs.pinTry("bob", "events", "--rev", "no-such-ref"); ok {
		t.Fatal("an unknown revision is an error")
	}
	if _, ok := cs.pinTry("bob", "events", "--rev", "--upload-pack=x"); ok {
		t.Fatal("a revision that looks like an option is refused")
	}
}

// --rev against the working tree: an uncommitted change to a tracked ticket
// with no log line is an edit; an untouched ticket is nothing.
func TestEventsRevSeesUnexplainedEdits(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.as("alice", "todo", "one")
	cs.as("alice", "todo", "two")
	cs.commitAll("alice", "tickets")
	if r := eventsJSON(cs, "alice", "--rev", "HEAD"); r.Count != 0 {
		t.Fatalf("nothing changed since HEAD: %v", kindsOf(r))
	}
	cs.as("alice", "tag", "2", "ui")
	r := eventsJSON(cs, "alice", "--rev", "HEAD")
	if r.Count != 1 || hasEvent(r, "edited", 2) == nil {
		t.Fatalf("want one edit on ticket 2: %v", kindsOf(r))
	}
}

// Review finding 1: a scope migrated to keys between REV and now. The ticket
// as it was has a number; as it is, a key and that number as legacy_id. They
// are one ticket, not one removed and one created.
func TestEventsRevAcrossKeyMigration(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "keys", "off")
	cs.as("alice", "todo", "legacy one")
	cs.as("alice", "todo", "legacy two")
	cs.commitAll("alice", "numbered")
	cs.pin("alice", "keys", "--apply")
	cs.as("alice", "note", "2", "after the move")
	r := eventsJSON(cs, "alice", "--rev", "HEAD")
	for _, ev := range r.Events {
		if ev.Kind == "removed" || ev.Kind == "created" {
			t.Fatalf("a migrated ticket is the same ticket: %v", kindsOf(r))
		}
	}
	if hasEvent(r, "note", 2) == nil {
		t.Fatalf("the new note on the migrated ticket is the news: %v", kindsOf(r))
	}
}

// Review findings 2, 3 and 4: what counts as unblocked.
func TestEventsUnblockedOnlyWhenReadyAndWaiting(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init", "--default", "shared")
	cs.as("alice", "todo", "the dependency")
	cs.as("alice", "todo", "blocked waiter", "depends:1")
	cs.as("alice", "block", "2")
	cs.as("alice", "todo", "deferred waiter", "depends:1")
	cs.as("alice", "defer", "3")
	cs.as("alice", "todo", "--private", "private waiter", "depends:1")
	cs.as("alice", "todo", "real waiter", "depends:1")
	cs.commitAll("alice", "base")
	later()
	cs.as("alice", "done", "1")
	later()
	cs.as("alice", "todo", "late waiter", "depends:1")

	r := eventsJSON(cs, "alice")
	got := map[string]bool{}
	for _, ev := range r.Events {
		if ev.Kind == "unblocked" {
			got[ev.Title] = true
			if ev.Visibility == "" {
				t.Errorf("an unblocked event carries visibility like the rest: %+v", ev)
			}
		}
	}
	if len(got) != 2 || !got["real waiter"] || !got["private waiter"] {
		t.Fatalf("by the clock: the two that can be started and were waiting, got %v", got)
	}
	// --rev is about what git carried: the private ticket is not in it
	r = eventsJSON(cs, "alice", "--rev", "HEAD")
	for _, ev := range r.Events {
		if strings.Contains(ev.Title, "private") {
			t.Fatalf("a private ticket in --rev: %+v", ev)
		}
	}
	if hasEvent(r, "unblocked", 5) == nil {
		t.Fatalf("the shared waiter is unblocked in --rev too: %v", kindsOf(r))
	}
}

// Review findings 5, 8, 11 and 13, in one scope.
func TestEventsEntryDetails(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.as("alice", "todo", "a ticket")
	cs.as("alice", "note", "1", "typed right after")
	cs.as("alice", "pri", "1", "2")
	cs.as("alice", "pri", "1", "0")
	cs.as("alice", "note", "1", "see the log [by mallory@evil]")

	r := eventsJSON(cs, "alice")
	// 13: within a second, the creation comes before the note
	if r.Events[0].Kind != "created" {
		t.Fatalf("created sorts first within its second: %v", kindsOf(r))
	}
	// 5: a first priority and a cleared one are priority events
	var pris []string
	for _, ev := range r.Events {
		if ev.Kind == "priority" {
			pris = append(pris, ev.From+">"+ev.To)
		}
	}
	if strings.Join(pris, " ") != ">2 2>" {
		t.Fatalf("priority events: %v (all: %v)", pris, kindsOf(r))
	}
	// 8: a note is nobody's by its text
	for _, ev := range r.Events {
		if ev.Kind == "note" && (ev.Actor != "" || (strings.Contains(ev.Message, "see the log") && !strings.HasSuffix(ev.Message, "[by mallory@evil]"))) {
			t.Fatalf("a note keeps its words and names no actor: %+v", ev)
		}
	}
	if got := eventsJSON(cs, "alice", "--by", "mallory"); got.Count != 0 {
		t.Fatalf("--by must not match a note's text: %v", kindsOf(got))
	}
	if _, ok := cs.pinTry("alice", "events", "--kind", " , "); ok {
		t.Fatal("--kind with no kind in it is an error")
	}

	// 11: a second note with the same words is still a new note
	cs.commitAll("alice", "base")
	cs.as("alice", "note", "1", "ping")
	cs.commitAll("alice", "one ping")
	cs.as("alice", "note", "1", "ping")
	rev := eventsJSON(cs, "alice", "--rev", "HEAD")
	if rev.Count != 1 || rev.Events[0].Kind != "note" {
		t.Fatalf("the repeated note is a note event: %v", kindsOf(rev))
	}
}

// Review finding 6: a README or loose notes under tasks/ is not a ticket.
func TestEventsIgnoreNonTickets(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.as("alice", "todo", "a ticket")
	cs.commitAll("alice", "base")
	for name, text := range map[string]string{"README.md": "# About these tasks\n", "notes.md": "just notes\n"} {
		if err := os.WriteFile(filepath.Join(cs.dir("alice"), "tasks", name), []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if r := eventsJSON(cs, "alice", "--rev", "HEAD"); r.Count != 0 {
		t.Fatalf("non-tickets make no events: %+v", r.Events)
	}
	cs.commitAll("alice", "readme")
	if err := os.Remove(filepath.Join(cs.dir("alice"), "tasks", "README.md")); err != nil {
		t.Fatal(err)
	}
	if r := eventsJSON(cs, "alice", "--rev", "HEAD"); r.Count != 0 {
		t.Fatalf("a removed README is not a removed ticket: %+v", r.Events)
	}
}

// Review finding 10: a cutoff inside a second keeps the lines of that second.
func TestEventsCutoffInsideASecond(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.as("alice", "todo", "a ticket")
	st := showJSON(cs, "alice", "1")
	cut := st.CreatedAt.Truncate(time.Second).Add(200 * time.Millisecond)
	if !st.CreatedAt.After(cut) {
		cut = st.CreatedAt.Truncate(time.Second).Add(time.Millisecond)
	}
	r := eventsJSON(cs, "alice", "--since", cut.UTC().Format(time.RFC3339Nano))
	if hasEvent(r, "created", 1) == nil || hasEvent(r, "edited", 1) != nil {
		t.Fatalf("the creation is in the window, and is not an unexplained edit: %v", kindsOf(r))
	}
}

// Review finding 12: a ticket removed from a scope with local numbers is
// named by its key, not as number 0.
func TestEventsRemovedInLocalNumberScope(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init", "--default", "shared")
	cs.as("alice", "todo", "to be removed")
	cs.commitAll("alice", "base")
	key := showJSON(cs, "alice", "1").Key
	if err := os.Remove(filepath.Join(cs.dir("alice"), oneTicket(cs, "alice", "to-be-removed"))); err != nil {
		t.Fatal(err)
	}
	r := eventsJSON(cs, "alice", "--rev", "HEAD")
	if r.Count != 1 || r.Events[0].Kind != "removed" || r.Events[0].Key != key {
		t.Fatalf("want one removal carrying the key: %+v", r.Events)
	}
	if text := cs.pin("alice", "events", "--rev", "HEAD"); strings.Contains(text, "#0 ") {
		t.Fatalf("a removed ticket is not shown as #0:\n%s", text)
	}
}

// Review finding 9: a C1 control character on its own is stripped too.
func TestStripControlC1(t *testing.T) {
	if got := stripControl("c1 only \u009b2Jclear"); got != "c1 only 2Jclear" {
		t.Fatalf("got %q", got)
	}
	if got := stripControl("caf\u00e9 \u00a0ok"); got != "caf\u00e9 \u00a0ok" {
		t.Fatalf("ordinary Latin-1 letters must stay: %q", got)
	}
}
