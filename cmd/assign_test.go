package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

type listedTask struct {
	ID       int    `json:"id"`
	Title    string `json:"title"`
	Assignee string `json:"assignee"`
	State    string `json:"state"`
}

func lsJSON(cs *cloneSet, name string, args ...string) []listedTask {
	cs.t.Helper()
	out := cs.pin(name, append([]string{"ls", "--json"}, args...)...)
	var tasks []listedTask
	// an empty list is this line, not [], and bridge_view.py reads it so
	if strings.TrimSpace(out) == "No matches found." {
		return nil
	}
	if err := json.Unmarshal([]byte(out), &tasks); err != nil {
		cs.t.Fatalf("pin ls --json: %v\n%s", err, out)
	}
	return tasks
}

func titlesOf(tasks []listedTask) string {
	var titles []string
	for _, t := range tasks {
		titles = append(titles, t.Title)
	}
	sort.Strings(titles) // pin ls groups by state; the tests ask who, not where
	return strings.Join(titles, ", ")
}

// pin #61 acceptance 1, 2 and 4: pin begun claims a ticket for the actor and
// logs it; pin assign sets several at once; pin ls filters by assignee and
// --json carries it; pin pri and the state commands take several ids.
func TestBegunClaimsAndAssignSetsSeveral(t *testing.T) {
	cs := newCloneSet(t, "alice")
	for _, title := range []string{"one", "two", "three", "four"} {
		cs.as("alice", "todo", title)
	}
	cs.as("alice", "begun", "1")
	raw := cs.read("alice", oneTicket(cs, "alice", "-one"))
	if !strings.Contains(raw, "assignee: alice@test") || !strings.Contains(raw, "Assigned to alice@test [by alice@test]") {
		t.Fatalf("pin begun should assign the ticket to the actor and log it:\n%s", raw)
	}
	// beginning it again changes nothing more
	cs.as("alice", "begun", "1")
	if n := strings.Count(cs.read("alice", oneTicket(cs, "alice", "-one")), "Assigned to"); n != 1 {
		t.Errorf("a second begun by the same person should not log a second claim, found %d", n)
	}

	out := cs.as("alice", "assign", "2", "3", "bob@elsewhere")
	if !strings.Contains(out, "Task 2 assigned to bob@elsewhere") || !strings.Contains(out, "Task 3 assigned to bob@elsewhere") {
		t.Fatalf("pin assign with several ids should set them all:\n%s", out)
	}
	if got := titlesOf(lsJSON(cs, "alice", "--assignee", "bob")); got != "three, two" {
		t.Errorf("--assignee bob should match bob on any host: %q", got)
	}
	if got := titlesOf(lsJSON(cs, "alice", "--assignee", "bob@other")); got != "" {
		t.Errorf("a full actor must match exactly: %q", got)
	}
	if got := titlesOf(lsJSON(cs, "alice", "--mine")); got != "one" {
		t.Errorf("--mine should list what the actor holds: %q", got)
	}
	if got := titlesOf(lsJSON(cs, "alice", "--unassigned")); got != "four" {
		t.Errorf("--unassigned should list what nobody holds: %q", got)
	}
	for _, task := range lsJSON(cs, "alice") {
		want := map[string]string{"one": "alice@test", "two": "bob@elsewhere", "three": "bob@elsewhere", "four": ""}[task.Title]
		if task.Assignee != want {
			t.Errorf("--json should carry the assignee of %q: got %q, want %q", task.Title, task.Assignee, want)
		}
	}
	if plain := cs.pin("alice", "ls"); !strings.Contains(plain, "@bob@elsewhere") || !strings.Contains(plain, "@alice@test") {
		t.Errorf("pin ls should show who holds a ticket:\n%s", plain)
	}
	if show := cs.pin("alice", "show", "2"); !strings.Contains(show, "Assignee: bob@elsewhere") {
		t.Errorf("pin show should print the assignee:\n%s", show)
	}

	// taking over someone's ticket is allowed, and said
	cs.as("alice", "begun", "2")
	raw = cs.read("alice", oneTicket(cs, "alice", "-two"))
	if !strings.Contains(raw, "Assigned to alice@test (was bob@elsewhere)") {
		t.Errorf("a takeover should be logged with whose it was:\n%s", raw)
	}
	out = cs.as("alice", "assign", "2", "3", "--clear")
	if !strings.Contains(out, "Task 3: assignee cleared (was bob@elsewhere)") {
		t.Errorf("--clear should say whose it was:\n%s", out)
	}
	if got := titlesOf(lsJSON(cs, "alice", "--unassigned")); got != "four, three, two" {
		t.Errorf("cleared tickets are unassigned: %q", got)
	}
	cs.as("alice", "assign", "4", "--me")
	if got := titlesOf(lsJSON(cs, "alice", "--mine")); got != "four, one" {
		t.Errorf("--me should assign to the actor: %q", got)
	}

	// an id that does not exist changes nothing at all
	before := treeOf(t, cs.dir("alice"))
	if out, ok := cs.pinTry("alice", "assign", "3", "99", "carol"); ok {
		t.Fatalf("an unknown id should fail the command:\n%s", out)
	}
	if why, same := sameTree(before, treeOf(t, cs.dir("alice"))); !same {
		t.Fatalf("a refused assign changed a ticket (%s)", why)
	}

	// the other bulk forms
	cs.as("alice", "pri", "1", "2", "3", "1")
	cs.as("alice", "done", "2", "3")
	cs.as("alice", "block", "1", "4")
	for _, task := range lsJSON(cs, "alice", "--state", "DONE") {
		if task.Title != "two" && task.Title != "three" {
			t.Errorf("pin done with several ids: unexpected %q", task.Title)
		}
	}
	for _, f := range []string{"-one", "-two", "-three"} {
		if !strings.Contains(cs.read("alice", oneTicket(cs, "alice", f)), "priority: 1") {
			t.Errorf("pin pri with several ids should set them all (%s)", f)
		}
	}
	if got := len(lsJSON(cs, "alice", "--state", "BLOCK")); got != 2 {
		t.Errorf("pin block with several ids should move both, got %d", got)
	}
}

// pin #61 acceptance 3: two branches that each claim one task merge with both
// claims in the log, the later claim standing, and pin doctor lists the clash
// until someone confirms it.
func TestTwoClaimsMergeAndDoctorListsTheClash(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice", "bob")
	rel := sharedTicket(cs)
	cs.pin("bob", "hooks", "install", "--pin", pinBin)

	cs.as("alice", "begun", "1")
	cs.commitAll("alice", "alice claims it")
	cs.push("alice")
	later()
	cs.as("bob", "begun", "1")
	cs.commitAll("bob", "bob claims it")
	if out, err := cs.pullMerge("bob"); err != nil {
		t.Fatalf("two claims should merge by structure: %v\n%s", err, out)
	}
	merged := cs.read("bob", rel)
	for _, want := range []string{
		"Assigned to alice@test [by alice@test]",
		"Assigned to bob@test [by bob@test]",
		"assignee: bob@test",
		"Merge: assignee alice@test (set by alice@test) overruled by bob@test [by merge]",
	} {
		if !strings.Contains(merged, want) {
			t.Errorf("the merged ticket should hold %q:\n%s", want, merged)
		}
	}
	out, ok := cs.pinTry("bob", "doctor")
	if ok || !strings.Contains(out, "merge_claim_clash") {
		t.Fatalf("pin doctor should list the two claims:\n%s", out)
	}
	cs.as("bob", "resolve", "--confirm", "1")
	if out, ok := cs.pinTry("bob", "doctor"); !ok {
		t.Fatalf("once confirmed, doctor should be clean:\n%s", out)
	}

	// one side claims, the other only notes: no clash
	cs.commitAll("bob", "merged and confirmed")
	cs.push("bob")
	cs.pullMerge("alice")
	cs.as("alice", "assign", "1", "carol")
	cs.commitAll("alice", "hand it to carol")
	cs.push("alice")
	later()
	cs.as("bob", "note", "1", "a remark")
	cs.commitAll("bob", "a note")
	if out, err := cs.pullMerge("bob"); err != nil {
		t.Fatalf("merge: %v\n%s", err, out)
	}
	if got := cs.read("bob", rel); !strings.Contains(got, "assignee: carol") || strings.Count(got, "Merge: assignee") != 1 {
		t.Errorf("a change on one side simply stands, with no new clash:\n%s", got)
	}
}

// What the adversarial review of pin #61 found (2026-11-30), a test each.

func TestAssigneeEdges(t *testing.T) {
	cs := newCloneSet(t, "alice")
	// a ticket born in progress belongs to whoever made it
	cs.as("alice", "begun", "started as I wrote it down")
	cs.as("alice", "todo", "an ordinary one")
	if raw := cs.read("alice", oneTicket(cs, "alice", "started-as-i-wrote")); !strings.Contains(raw, "assignee: alice@test") || !strings.Contains(raw, "Assigned to alice@test") {
		t.Fatalf("a ticket created in BEGUN should be claimed:\n%s", raw)
	}
	if raw := cs.read("alice", oneTicket(cs, "alice", "an-ordinary-one")); strings.Contains(raw, "assignee") {
		t.Errorf("a ticket created in TODO has no assignee:\n%s", raw)
	}

	// forgetting the name is not assigning to a person called 2
	before := treeOf(t, cs.dir("alice"))
	for _, args := range [][]string{{"assign", "1", "2"}, {"assign", "1", showJSON(cs, "alice", "2").Key}, {"assign", "1", "@host"}} {
		if out, ok := cs.pinTry("alice", args...); ok {
			t.Errorf("pin %s should be refused:\n%s", strings.Join(args, " "), out)
		}
	}
	if why, same := sameTree(before, treeOf(t, cs.dir("alice"))); !same {
		t.Fatalf("a refused assign changed a ticket (%s)", why)
	}

	// an empty name must not turn the filter off
	t.Setenv("PIN_ACTOR", "@host")
	if out, ok := cs.pinTry("alice", "ls", "--mine"); ok {
		t.Errorf("--mine with no name must fail, not list everything:\n%s", out)
	}
	t.Setenv("PIN_ACTOR", "alice@test")
	if out, ok := cs.pinTry("alice", "ls", "--assignee", ""); ok {
		t.Errorf("--assignee with an empty name must fail:\n%s", out)
	}

	// a name cannot carry what would break a log line or a terminal
	if got := sanitizeActor("al(ice) \x1b[31mred@x"); strings.ContainsAny(got, "() \x1b") || !strings.HasPrefix(got, "al-ice-") {
		t.Errorf("sanitizeActor left something unsafe: %q", got)
	}

	// an older pin drops the field on rewrite; doctor says what was lost
	path := oneTicket(cs, "alice", "started-as-i-wrote")
	raw := cs.read("alice", path)
	stripped := strings.Replace(raw, "assignee: alice@test\n", "", 1)
	if stripped == raw {
		t.Fatal("fixture: no assignee line to strip")
	}
	os.WriteFile(filepath.Join(cs.dir("alice"), path), []byte(stripped), 0644)
	out, ok := cs.pinTry("alice", "doctor")
	if ok || !strings.Contains(out, "assignee_mismatch") || !strings.Contains(out, "alice@test") {
		t.Fatalf("doctor should say the log and the field disagree, and who it was:\n%s", out)
	}
	cs.as("alice", "assign", "1", "--me")
	if out, ok := cs.pinTry("alice", "doctor"); !ok {
		t.Fatalf("restoring the field should clear it:\n%s", out)
	}
}

// Two agents on one machine have one name. Their two claims leave the field
// the same on both sides, and must still show as two claims.
func TestTwoClaimsUnderOneNameStillShow(t *testing.T) {
	a := edit(mergeBase, "priority: 2", "priority: 2\nassignee: agent:claude@mj", "state: TODO", "state: BEGUN",
		"- 2026-01-01T00:00:00Z: Created task", "- 2026-01-01T00:00:00Z: Created task\n- 2026-01-01T06:00:00Z: State changed from TODO to BEGUN [by agent:claude@mj]\n- 2026-01-01T06:00:00Z: Assigned to agent:claude@mj [by agent:claude@mj]")
	b := edit(mergeBase, "priority: 2", "priority: 2\nassignee: agent:claude@mj", "state: TODO", "state: BEGUN",
		"- 2026-01-01T00:00:00Z: Created task", "- 2026-01-01T00:00:00Z: Created task\n- 2026-01-01T07:30:00Z: State changed from TODO to BEGUN [by agent:claude@mj]\n- 2026-01-01T07:30:00Z: Assigned to agent:claude@mj [by agent:claude@mj]")
	ab, ba := mustMerge(t, mergeBase, a, b), mustMerge(t, mergeBase, b, a)
	if string(ab.Text) != string(ba.Text) {
		t.Fatalf("the merge depends on the side:\n%s\n---\n%s", ab.Text, ba.Text)
	}
	text := string(ab.Text)
	if !strings.Contains(text, "Merge: both sides claimed this ticket as agent:claude@mj [by merge]") {
		t.Fatalf("two claims under one name should be recorded:\n%s", text)
	}
	body := text[strings.Index(text, "\n---\n")+5:]
	if _, claim := openClashes(body); claim == "" {
		t.Errorf("doctor should have a claim clash to list:\n%s", body)
	}
	// one claim, and the same claim seen from both sides, is not a clash
	if got := string(mustMerge(t, mergeBase, a, a).Text); strings.Contains(got, "both sides claimed") {
		t.Errorf("the same claim on both sides is one claim:\n%s", got)
	}
}

// A confirmation covers the clashes it names. One that a later merge brings
// in, stamped earlier than the confirmation, has not been looked at. And a
// claim that a later clear swept away is a clash too.
func TestConfirmationCoversOnlyWhatItNames(t *testing.T) {
	log := "## Log\n\n" +
		"- 2026-01-01T05:00:00Z: Merge: assignee alice@x (set by alice@x) overruled by carol@z [by merge]\n" +
		"- 2026-01-01T06:00:00Z: Merge: assignee bob@y (set by bob@y) overruled by carol@z [by merge]\n" +
		"- 2026-01-01T06:00:02Z: Merge clash confirmed: assignee stays carol@z (bob@y overruled by carol@z) [by bob@y]\n"
	if _, claim := openClashes(log); claim != "alice@x overruled by carol@z" {
		t.Errorf("the earlier-stamped clash was never confirmed, got %q", claim)
	}
	confirmed := log + "- 2026-01-01T08:00:00Z: Merge clash confirmed: assignee stays carol@z (alice@x overruled by carol@z) [by bob@y]\n"
	if done, claim := openClashes(confirmed); done != "" || claim != "" {
		t.Errorf("both are confirmed now: %q %q", done, claim)
	}
	cleared := "## Log\n\n- 2026-01-01T06:00:00Z: Merge: assignee alice@x (set by alice@x) overruled by none [by merge]\n"
	if _, claim := openClashes(cleared); claim == "" {
		t.Error("a claim swept away by a clear on the other branch should be listed")
	}
	taken := "## Log\n\n- 2026-01-01T06:00:00Z: Merge: assignee none overruled by alice@x [by merge]\n"
	if _, claim := openClashes(taken); claim != "" {
		t.Errorf("a clear overruled by a claim took nothing from anyone: %q", claim)
	}
}

// What the second review pass on pin #61 found.
func TestAssigneeSecondPass(t *testing.T) {
	// the same two people clashing again after a confirmation is a new clash
	log := "## Log\n\n" +
		"- 2026-01-01T06:00:00Z: Merge: assignee alice@x (set by alice@x) overruled by bob@y [by merge]\n" +
		"- 2026-01-01T06:00:05Z: Merge clash confirmed: assignee stays bob@y (alice@x overruled by bob@y) [by bob@y]\n"
	if _, claim := openClashes(log); claim != "" {
		t.Fatalf("confirmed: %q", claim)
	}
	again := log + "- 2026-01-02T09:00:00Z: Merge: assignee alice@x (set by alice@x) overruled by bob@y [by merge]\n"
	if _, claim := openClashes(again); claim == "" {
		t.Error("a second clash between the same two people, after the confirmation, should be listed")
	}

	// one claim that reached both sides is one claim, whatever else one side did
	claim := "- 2026-01-01T06:00:00Z: Assigned to alice@x [by alice@x]"
	a := edit(mergeBase, "priority: 2", "priority: 2\nassignee: alice@x",
		"- 2026-01-01T00:00:00Z: Created task", "- 2026-01-01T00:00:00Z: Created task\n"+claim)
	b := edit(mergeBase, "priority: 2", "priority: 2\nassignee: alice@x",
		"- 2026-01-01T00:00:00Z: Created task", "- 2026-01-01T00:00:00Z: Created task\n"+claim+
			"\n- 2026-01-01T07:00:00Z: Assigned to bob@y (was alice@x) [by bob@y]\n- 2026-01-01T08:00:00Z: Assigned to alice@x (was bob@y) [by alice@x]")
	if got := string(mustMerge(t, mergeBase, a, b).Text); strings.Contains(got, "both sides claimed") {
		t.Errorf("one side added no claim of its own:\n%s", got)
	}

	// a clock that ran ahead: the last line says who has it, not the newest stamp
	skewed := "## Log\n\n- 2027-01-01T00:00:00Z: Assigned to alice@x [by alice@x]\n- 2026-06-01T00:00:00Z: Assigned to bob@y (was alice@x) [by bob@y]\n"
	if who, ok := assigneeByLog(skewed); !ok || !who["bob@y"] || who["alice@x"] {
		t.Errorf("the last assignment line decides: %v", who)
	}

	// a number with no ticket behind it can be a person's id
	cs := newCloneSet(t, "alice")
	cs.as("alice", "todo", "a ticket")
	if out, ok := cs.pinTry("alice", "assign", "1", "104233"); !ok {
		t.Errorf("a staff number that names no ticket should be accepted:\n%s", out)
	}
}
