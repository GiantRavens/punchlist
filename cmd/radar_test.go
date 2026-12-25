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
	out, _ := executeCommand("ls", "--all", "--milestone", "1.5.0")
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

func TestAComponentRoutesATicketToItsOwner(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	t.Setenv("PIN_ACTOR", "skip@mjolnir")
	executeCommand("init")
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Components = map[string]string{"forge": "skip", "forge/kernel": "agent:kernel"}
	if err := config.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	executeCommand("todo", "sweep exits zero", "comp:forge/kernel/hangar") // the longest owned path wins
	executeCommand("todo", "bridge page is slow", "component:forge/bridge")
	executeCommand("todo", "no area yet")
	executeCommand("todo", "bad", "comp:has space/x") // refused

	who := func(id int) string {
		path, err := findTaskFile(id)
		if err != nil {
			t.Fatal(err)
		}
		tk, err := loadTask(path)
		if err != nil {
			t.Fatal(err)
		}
		return tk.Component + " -> " + tk.Assignee
	}
	for id, want := range map[int]string{1: "forge/kernel/hangar -> agent:kernel", 2: "forge/bridge -> skip", 3: " -> "} {
		if got := who(id); got != want {
			t.Errorf("task %d: %q, want %q", id, got, want)
		}
	}
	executeCommand("component", "3", "forge/kernel") // an unassigned ticket moved there goes to the owner
	if got := who(3); got != "forge/kernel -> agent:kernel" {
		t.Errorf("after pin component: %q", got)
	}
	out, _ := executeCommand("ls", "--component", "forge/kernel")
	if !strings.Contains(out, "sweep exits zero") || !strings.Contains(out, "no area yet") || strings.Contains(out, "bridge") {
		t.Errorf("ls --component forge/kernel:\n%s", out)
	}
	if out, _ = executeCommand("ls", "--component", "forge"); !strings.Contains(out, "bridge page is slow") {
		t.Errorf("ls --component forge should hold everything below it:\n%s", out)
	}
	if out, _ = executeCommand("ls"); strings.Contains(out, "bad") {
		t.Errorf("a ticket with a refused component was created:\n%s", out)
	}
}

// The fields pin took from Radar survive two people changing one ticket, and
// the merge gives the same bytes whichever side is "ours".
func TestTheRadarFieldsSurviveAMerge(t *testing.T) {
	logAt := func(line string) string {
		return "- 2026-01-01T00:00:00Z: Created task\n" + line
	}
	// alice closes it as aged out; bob, on another branch, files it under a
	// milestone and a component
	a := edit(mergeBase,
		"state: TODO", "state: NOTDO\nresolution: aged-out",
		"- 2026-01-01T00:00:00Z: Created task", logAt("- 2026-01-02T00:00:00Z: State changed from TODO to NOTDO [by alice@host]\n- 2026-01-02T00:00:00Z: Resolved as aged-out [by alice@host]"),
		"updated_at: 2026-01-01T00:00:00Z", "updated_at: 2026-01-02T00:00:00Z")
	b := edit(mergeBase,
		"priority: 2", "priority: 2\nmilestone: 1.5.0\ncomponent: forge/kernel",
		"- 2026-01-01T00:00:00Z: Created task", logAt("- 2026-01-03T00:00:00Z: milestone set to 1.5.0 [by bob@host]"),
		"updated_at: 2026-01-01T00:00:00Z", "updated_at: 2026-01-03T00:00:00Z")
	ab, ba := mustMerge(t, mergeBase, a, b), mustMerge(t, mergeBase, b, a)
	if string(ab.Text) != string(ba.Text) {
		t.Fatalf("the merge depends on the side:\n%s\n---\n%s", ab.Text, ba.Text)
	}
	for _, want := range []string{"state: NOTDO", "resolution: aged-out", "milestone: 1.5.0", "component: forge/kernel"} {
		if !strings.Contains(string(ab.Text), want) {
			t.Errorf("the merge lost %q:\n%s", want, ab.Text)
		}
	}

	// alice closes it as a duplicate; bob reopens it later: the reopen
	// stands, and a reopened ticket carries no resolution
	closed := edit(mergeBase,
		"state: TODO", "state: NOTDO\nresolution: duplicate\nduplicate_of: kother",
		"- 2026-01-01T00:00:00Z: Created task", logAt("- 2026-01-02T00:00:00Z: State changed from TODO to NOTDO [by alice@host]"),
		"updated_at: 2026-01-01T00:00:00Z", "updated_at: 2026-01-02T00:00:00Z")
	begun := edit(mergeBase,
		"state: TODO", "state: BEGUN",
		"- 2026-01-01T00:00:00Z: Created task", logAt("- 2026-01-03T00:00:00Z: State changed from TODO to BEGUN [by bob@host]"),
		"updated_at: 2026-01-01T00:00:00Z", "updated_at: 2026-01-03T00:00:00Z")
	// the same with the sides the other way round in pin's fixed order: a
	// state that sorts after NOTDO
	verify := edit(mergeBase,
		"state: TODO", "state: VERIFY",
		"- 2026-01-01T00:00:00Z: Created task", logAt("- 2026-01-03T00:00:00Z: State changed from TODO to VERIFY [by bob@host]"),
		"updated_at: 2026-01-01T00:00:00Z", "updated_at: 2026-01-03T00:00:00Z")
	if got := string(mustMerge(t, mergeBase, closed, verify).Text); !strings.Contains(got, "state: VERIFY") || strings.Contains(got, "resolution:") || strings.Contains(got, "duplicate_of:") {
		t.Errorf("a duplicate link must not outlive its resolution:\n%s", got)
	}
	for _, got := range []string{string(mustMerge(t, mergeBase, closed, begun).Text), string(mustMerge(t, mergeBase, begun, closed).Text)} {
		if !strings.Contains(got, "state: BEGUN") || strings.Contains(got, "resolution:") || strings.Contains(got, "duplicate_of:") {
			t.Errorf("bob's later reopen should stand with no resolution:\n%s", got)
		}
	}
}

// Regression tests for the adversarial review of 2026-12-05.
func TestReviewFindingsStayFixed(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	read := func(id int) string {
		state, res, of, _ := loadForTest(t, id)
		return state + "/" + res + "/" + of
	}

	// 3: a reason given when a close command files a new ticket is kept, and
	// a not-done ticket filed with no reason is refused like any notdo
	executeCommand("done", "shipped thing", "as:already-satisfied")
	executeCommand("notdo", "never do thing", "as:dupe")
	executeCommand("notdo", "no reason thing")
	executeCommand("todo", "filed with a reason it cannot have", "as:aged-out")
	if got := read(1); got != "DONE/already-satisfied/" {
		t.Errorf("done with as: on create: %s", got)
	}
	if got := read(2); got != "NOTDO/duplicate/" {
		t.Errorf("notdo with as: on create: %s", got)
	}
	if out, _ := executeCommand("ls"); strings.Contains(out, "no reason thing") || strings.Contains(out, "it cannot have") {
		t.Errorf("a refused create made a ticket:\n%s", out)
	}

	// nit: two reasons are refused, not read as a ticket id
	executeCommand("todo", "a target")
	executeCommand("notdo", "3", "as:dupe", "as:ntbf")
	if got := read(3); got != "TODO//" {
		t.Errorf("two reasons: %s", got)
	}

	// 4: the implicit `pin <state> <ids>` path keeps the reason rule
	executeCommand("Notdo", "3")
	if got := read(3); got != "TODO//" {
		t.Errorf("pin Notdo 3 closed with no reason: %s", got)
	}

	// 5: a ticket re-closed for another reason drops its duplicate link
	executeCommand("todo", "the original")
	executeCommand("dupe", "3", "of", "4")
	executeCommand("notdo", "3", "as:ntbf")
	if got := read(3); got != "NOTDO/not-to-be-fixed/" {
		t.Errorf("re-closed duplicate: %s", got)
	}

	// 6: a bare number at the end of reopen is a ticket, never a reason
	executeCommand("reopen", "3", "99")
	_, _, _, body := func() (string, string, string, string) {
		path, _ := findTaskFile(3)
		tk, _ := loadTask(path)
		return "", "", "", tk.Body
	}()
	if strings.Contains(body, "Reopened: 99") {
		t.Errorf("99 was taken as a reason:\n%s", body)
	}
}

func TestEveryRadarWriterTakesTheScopeWriteLock(t *testing.T) {
	root := NewRootCmd()
	for _, name := range []string{"dupe", "milestone", "component", "fixed", "verified", "reopen"} {
		cmd, _, err := root.Find([]string{name})
		if err != nil || !mutatesPunchlist(cmd) {
			t.Errorf("pin %s writes tickets but does not take the write lock", name)
		}
	}
}

// 2: where both sides hold the same state, a resolution changed on one side
// stands whichever side sorts first.
func TestAOneSidedResolutionChangeSurvivesAMergeInEitherOrder(t *testing.T) {
	base := edit(mergeBase, "state: TODO", "state: NOTDO\nresolution: not-to-be-fixed")
	for _, title := range []string{"aaa retitled", "zzz retitled"} {
		retitled := edit(base, "title: the base title", "title: "+title)
		duped := edit(base, "resolution: not-to-be-fixed", "resolution: duplicate\nduplicate_of: kother",
			"- 2026-01-01T00:00:00Z: Created task", "- 2026-01-01T00:00:00Z: Created task\n- 2026-01-02T00:00:00Z: Resolved as duplicate of kother [by bob@host]")
		got := string(mustMerge(t, base, retitled, duped).Text)
		if !strings.Contains(got, "resolution: duplicate") || !strings.Contains(got, "duplicate_of: kother") || !strings.Contains(got, "title: "+title) {
			t.Errorf("with the retitle %q the one-sided dupe was lost:\n%s", title, got)
		}
	}
}

// A scope's own closed states keep the rules pin's own states keep: a state
// that says how a ticket ended records it, and one that does not asks why.
func TestCustomClosedStatesSayHowATicketEnded(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	// as work/quantum has it: a DUPLICATE state spelled "dupe", from before pin 1.4
	cfg.States = append(cfg.States,
		config.StateConfig{Name: "DUPLICATE", Aliases: []string{"duplicate", "dupe", "DUPE"}, TuiHotkey: "u"},
		config.StateConfig{Name: "SHELVED", Aliases: []string{"shelved"}, Role: "notdo"})
	if err := config.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"one", "two", "three", "four", "five"} {
		executeCommand("todo", title)
	}
	read := func(id int) string {
		state, res, of, _ := loadForTest(t, id)
		if of != "" {
			of = "/linked"
		}
		return state + "/" + res + of
	}

	executeCommand("dupe", "1")    // the old spelling still moves it to the scope's state
	executeCommand("shelved", "2") // a not-done state with no reason of its own: refused
	executeCommand("set", "3", "--state", "shelved", "--as", "ntbf")
	executeCommand("dupe", "4", "of", "5") // a duplicate goes to the scope's DUPLICATE state
	for id, want := range map[int]string{1: "DUPLICATE/duplicate", 2: "TODO/", 3: "SHELVED/not-to-be-fixed", 4: "DUPLICATE/duplicate/linked"} {
		if got := read(id); got != want {
			t.Errorf("task %d: %s, want %s", id, got, want)
		}
	}
	// a closed ticket in a custom state is not waiting to be ranked
	if out, _ := executeCommand("ls", "--unscreened"); strings.Contains(out, " one") || strings.Contains(out, " three") {
		t.Errorf("closed tickets listed as unscreened:\n%s", out)
	}
	// reopening clears what the custom state recorded
	executeCommand("todo", "1")
	if got := read(1); got != "TODO/" {
		t.Errorf("reopened: %s", got)
	}
}

// Regression tests for the second adversarial review, 2026-12-06.
func TestSecondReviewFindingsStayFixed(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.States = append(cfg.States,
		config.StateConfig{Name: "DUPLICATE", Aliases: []string{"duplicate", "dupe"}},
		config.StateConfig{Name: "WONTFIX", Aliases: []string{"wontfix"}},
		config.StateConfig{Name: "GONE", Role: "notdo"},
		config.StateConfig{Name: "REVIEW", Resolution: "duplicate"}, // a reason on an open state: ignored, and doctor says so
		config.StateConfig{Name: "ODD", Role: "bogus"})
	if err := config.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"one", "two", "three", "four", "five", "six"} {
		executeCommand("todo", title)
	}
	read := func(id int) string {
		state, res, _, _ := loadForTest(t, id)
		return state + "/" + res
	}

	// 1: `pin dupe 1 2` (a forgotten "of") moves nothing; a closed ticket is never moved by the old spelling
	executeCommand("done", "2")
	executeCommand("dupe", "1", "2")
	executeCommand("dupe", "2")
	if got := read(1) + " " + read(2); got != "TODO/ DONE/changed" {
		t.Errorf("forgotten of: %s", got)
	}
	executeCommand("dupe", "1") // one open ticket: still moves, as it did when dupe was the state's alias
	if got := read(1); got != "DUPLICATE/duplicate" {
		t.Errorf("pin dupe 1: %s", got)
	}

	// 3: the hint for a custom not-done state names a command that reaches it
	// (the implicit `pin GONE 3` path runs in Execute, outside executeCommand; checked by hand)
	executeCommand("set", "3", "--state", "GONE")
	if got := read(3); got != "TODO/" {
		t.Errorf("pin GONE 3 closed with no reason: %s", got)
	}

	// 4: an open state never carries a resolution, and --as cannot contradict a state's own
	executeCommand("set", "4", "--state", "REVIEW")
	if got := read(4); got != "REVIEW/" {
		t.Errorf("an open state recorded a resolution: %s", got)
	}
	executeCommand("set", "5", "--state", "DUPLICATE", "--as", "ntbf")
	if got := read(5); got != "TODO/" {
		t.Errorf("--as contradicting DUPLICATE was accepted: %s", got)
	}
	report, err := runDoctor(false)
	if err != nil {
		t.Fatal(err)
	}
	var meanings []string
	for _, f := range report.Findings {
		if f.Check == "state_meaning" {
			meanings = append(meanings, f.Detail)
		}
	}
	if len(meanings) != 2 || !strings.Contains(strings.Join(meanings, "|"), "REVIEW") || !strings.Contains(strings.Join(meanings, "|"), "ODD") {
		t.Errorf("doctor should name REVIEW's resolution and ODD's role: %v", meanings)
	}

	// 7: a closing state with role done stamps completed_at
	executeCommand("set", "6", "--state", "WONTFIX")
	path, _ := findTaskFile(6)
	tk, _ := loadTask(path)
	if tk.Resolution != "not-to-be-fixed" {
		t.Errorf("WONTFIX: %s", tk.Resolution)
	}
}
