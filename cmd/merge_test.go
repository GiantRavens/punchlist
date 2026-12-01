package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// as runs pin in a clone under a person's name, so log lines say who.
func (cs *cloneSet) as(name string, args ...string) string {
	cs.t.Helper()
	cs.t.Setenv("PIN_ACTOR", name+"@test")
	return cs.pin(name, args...)
}

// later lets the next change carry a later second than the last: log
// timestamps are whole seconds, and "who acted later" is what settles a clash.
func later() { time.Sleep(1100 * time.Millisecond) }

// oneTicket is the single task file of a clone, relative to the clone.
func oneTicket(cs *cloneSet, name, slug string) string {
	cs.t.Helper()
	for _, f := range cs.taskFiles(name) {
		if strings.Contains(f, slug) {
			return filepath.Join("tasks", f)
		}
	}
	cs.t.Fatalf("no ticket named %s in %s: %v", slug, name, cs.taskFiles(name))
	return ""
}

// sharedTicket puts one full ticket on the remote and in both clones.
func sharedTicket(cs *cloneSet) string {
	cs.t.Helper()
	cs.as("alice", "todo", "--ticket", "ship the importer", "tags:{backend,q4}",
		"--problem", "Imports stall on large files.",
		"--approach", "Stream the file instead of loading it.",
		"--acceptance", "a 2 GB file imports", "--acceptance", "memory stays flat")
	cs.commitAll("alice", "the ticket")
	cs.push("alice")
	if out, err := cs.pullMerge("bob"); err != nil {
		cs.t.Fatalf("bob pull: %v\n%s", err, out)
	}
	return oneTicket(cs, "alice", "ship-the-importer")
}

// pin #60 acceptance 1 and 2. One branch ticks an acceptance item and sets
// DONE; the other adds a note and sets BEGUN. Without the driver git leaves
// conflict markers and `pin resolve` repairs the ticket; with the driver the
// merge does not stop; and the two give the identical file.
func TestTicketMergesByStructureThroughDriverAndResolve(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice", "bob")
	rel := sharedTicket(cs)

	cs.as("alice", "check", "1", "1")
	cs.as("alice", "done", "1")
	cs.commitAll("alice", "alice finishes it")
	cs.push("alice")
	later()
	cs.as("bob", "note", "1", "found a second stall in the parser")
	cs.as("bob", "begun", "1")
	cs.commitAll("bob", "bob picks it up")

	// a clone with no driver: plain git cannot merge the two
	out, err := cs.pullMerge("bob")
	if err == nil {
		t.Fatalf("without the driver the two edits should conflict:\n%s", out)
	}
	conflicted := cs.read("bob", rel)
	if !strings.Contains(conflicted, "<<<<<<<") {
		t.Fatalf("the fixture should be a conflicted ticket:\n%s", conflicted)
	}
	resolveOut := cs.pin("bob", "resolve")
	if !strings.Contains(resolveOut, "merged. Read it, then: git add") {
		t.Fatalf("pin resolve should merge it and say what to do next:\n%s", resolveOut)
	}
	resolved := cs.read("bob", rel)
	if staged := cs.git("bob", "diff", "--name-only", "--diff-filter=U"); !strings.Contains(staged, filepath.ToSlash(rel)) {
		t.Fatalf("pin resolve must not stage anything; the path should still be unmerged:\n%s", staged)
	}

	for _, want := range []string{
		"- [x] a 2 GB file imports",
		"- [ ] memory stays flat",
		"found a second stall in the parser",
		"[by alice@test]",
		"[by bob@test]",
		"Merge: state DONE (set by alice@test) overruled by BEGUN [by merge]",
		"state: BEGUN",
	} {
		if !strings.Contains(resolved, want) {
			t.Errorf("the merged ticket should hold %q:\n%s", want, resolved)
		}
	}
	if hasConflictMarkers(resolved) {
		t.Fatalf("the merged ticket still holds conflict markers:\n%s", resolved)
	}
	if strings.Contains(resolved, "completed_at") {
		t.Errorf("the state that stood is BEGUN, so the ticket must not keep a completion time:\n%s", resolved)
	}
	// every log entry of both sides, each once, in time order
	var stamps []string
	for _, line := range strings.Split(resolved[strings.Index(resolved, "## Log"):], "\n") {
		if m := entryStamp.FindStringSubmatch(line); m != nil {
			stamps = append(stamps, m[1])
		}
	}
	for i := 1; i < len(stamps); i++ {
		if stamps[i] < stamps[i-1] {
			t.Errorf("the log is out of time order: %v", stamps)
		}
	}
	if n := strings.Count(resolved, "Created task"); n != 1 {
		t.Errorf("an entry both sides share should appear once, found %d", n)
	}

	// the same merge with the driver installed does not stop
	cs.git("bob", "merge", "--abort")
	cs.pin("bob", "hooks", "install", "--pin", pinBin)
	if out, err := cs.pullMerge("bob"); err != nil {
		t.Fatalf("with the driver the merge should complete: %v\n%s", err, out)
	}
	if driven := cs.read("bob", rel); driven != resolved {
		t.Fatalf("the driver and pin resolve should give the identical file:\ndriver:\n%s\nresolve:\n%s", driven, resolved)
	}

	// doctor lists the DONE clash until someone has looked
	docOut, ok := cs.pinTry("bob", "doctor")
	if ok || !strings.Contains(docOut, "merge_state_clash") {
		t.Fatalf("pin doctor should list the overruled DONE:\n%s", docOut)
	}
	cs.as("bob", "resolve", "--confirm", "1")
	if docOut, ok := cs.pinTry("bob", "doctor"); !ok {
		t.Fatalf("once confirmed, doctor should be clean:\n%s", docOut)
	}
}

// pin #60 acceptance 3: tags merge as a set, and a bulk retag of many tasks
// merges cleanly with a branch that changed state on one of them.
func TestTagsMergeAsASetAndABulkRetagMergesCleanly(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice", "bob")
	sharedTicket(cs)
	for _, title := range []string{"second task", "third task", "fourth task"} {
		cs.as("alice", "todo", title, "tags:{backend}")
	}
	cs.commitAll("alice", "more tasks")
	cs.push("alice")
	if out, err := cs.pullMerge("bob"); err != nil {
		t.Fatalf("bob pull: %v\n%s", err, out)
	}
	cs.pin("bob", "hooks", "install", "--pin", pinBin)

	// alice retags everything; bob removes a different tag from one task and
	// starts another
	cs.as("alice", "tag", "1", "2", "3", "4", "ms14")
	cs.commitAll("alice", "bulk retag")
	cs.push("alice")
	later()
	cs.as("bob", "tag", "rm", "1", "q4")
	cs.as("bob", "begun", "3")
	cs.commitAll("bob", "bob's changes")

	if out, err := cs.pullMerge("bob"); err != nil {
		t.Fatalf("a bulk retag should merge with unrelated changes: %v\n%s", err, out)
	}
	first := cs.read("bob", oneTicket(cs, "bob", "ship-the-importer"))
	if !strings.Contains(first, "- ms14") || !strings.Contains(first, "- backend") || strings.Contains(first, "- q4") {
		t.Errorf("the add and the remove should both stand (backend, ms14; no q4):\n%s", first)
	}
	third := cs.read("bob", oneTicket(cs, "bob", "third-task"))
	if !strings.Contains(third, "- ms14") || !strings.Contains(third, "state: BEGUN") {
		t.Errorf("task 3 should be retagged and begun:\n%s", third)
	}
	for _, f := range cs.taskFiles("bob") {
		if hasConflictMarkers(cs.read("bob", filepath.Join("tasks", f))) {
			t.Errorf("%s holds conflict markers", f)
		}
	}
	if out, ok := cs.pinTry("bob", "doctor"); !ok {
		t.Fatalf("doctor should be clean after the merge:\n%s", out)
	}
}

// pin #60 acceptance 4: both branches rewrote the Problem section. That is a
// real conflict: the markers stay in that section only, the rest of the
// ticket is merged, and doctor lists the task.
func TestProseBothSidesRewroteKeepsMarkersInThatSectionOnly(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice", "bob")
	rel := sharedTicket(cs)
	cs.pin("bob", "hooks", "install", "--pin", pinBin)

	cs.as("alice", "problem", "1", "Imports stall on files over 1 GB because the whole file is read first.")
	cs.as("alice", "note", "1", "measured on the staging box")
	cs.commitAll("alice", "alice rewrites the problem")
	cs.push("alice")
	later()
	cs.as("bob", "problem", "1", "Imports time out: the parser holds a lock for the whole run.")
	cs.as("bob", "check", "1", "2")
	cs.commitAll("bob", "bob rewrites the problem")

	out, err := cs.pullMerge("bob")
	if err == nil {
		t.Fatalf("two rewrites of one section are a conflict git must report:\n%s", out)
	}
	merged := cs.read("bob", rel)
	problem := merged[strings.Index(merged, "## Problem"):strings.Index(merged, "## Approach")]
	rest := merged[:strings.Index(merged, "## Problem")] + merged[strings.Index(merged, "## Approach"):]
	if !hasConflictMarkers(problem) || !strings.Contains(problem, "over 1 GB") || !strings.Contains(problem, "holds a lock") {
		t.Fatalf("the Problem section should hold both versions between markers:\n%s", problem)
	}
	if hasConflictMarkers(rest) {
		t.Fatalf("the markers must stay in the Problem section only:\n%s", merged)
	}
	for _, want := range []string{"measured on the staging box", "- [x] memory stays flat"} {
		if !strings.Contains(rest, want) {
			t.Errorf("the rest of the ticket should be merged (%q):\n%s", want, merged)
		}
	}
	// the frontmatter is whole, so pin still reads the ticket, and doctor lists it
	if st := showJSON(cs, "bob", "1"); st.Title != "ship the importer" {
		t.Fatalf("the ticket should still be readable: %+v", st)
	}
	docOut, ok := cs.pinTry("bob", "doctor")
	if ok || !strings.Contains(docOut, "merge_conflict_markers") {
		t.Fatalf("pin doctor should list the ticket:\n%s", docOut)
	}
	// pin resolve says the same, and does not pretend it is done
	resOut, ok := cs.pinTry("bob", "resolve")
	if ok || !strings.Contains(resOut, "## Problem") {
		t.Fatalf("pin resolve should name the section still open and fail:\n%s", resOut)
	}
}

const mergeBase = `---
id: 7
key: kaaaab
title: the base title
state: TODO
priority: 2
tags:
  - one
  - two
created_at: 2026-01-01T00:00:00Z
updated_at: 2026-01-01T00:00:00Z
depends_on_keys:
  - kdepaa
---

# the base title

## Problem

The first line of the problem.
A middle line nobody touches.
Another line nobody touches.
The last line of the problem.

## Acceptance

- [ ] first item
- [x] second item

## Notes

- 2026-01-01T00:00:01Z: a note that will be removed
- 2026-01-01T00:00:02Z: a note that stays

## Log

- 2026-01-01T00:00:00Z: Created task
`

func mustMerge(t *testing.T, base, ours, theirs string) *mergeResult {
	t.Helper()
	res, err := mergeTicket([]byte(base), []byte(ours), []byte(theirs))
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func edit(text string, pairs ...string) string {
	for i := 0; i+1 < len(pairs); i += 2 {
		if !strings.Contains(text, pairs[i]) {
			panic("fixture has no " + pairs[i])
		}
		text = strings.Replace(text, pairs[i], pairs[i+1], 1)
	}
	return text
}

// The merge is the same whichever side is "ours": two checkouts that merge
// the same pair must produce the same bytes.
func TestMergeTicketDoesNotDependOnTheSide(t *testing.T) {
	a := edit(mergeBase,
		"state: TODO", "state: DONE",
		"priority: 2", "priority: 1",
		"title: the base title", "title: a title from a",
		"# the base title", "# a title from a",
		"The first line of the problem.", "The first line, as a rewrote it.",
		"  - two\n", "  - two\n  - from-a\n",
		"- [ ] first item", "- [x] first item",
		"- 2026-01-01T00:00:01Z: a note that will be removed\n", "",
		"- 2026-01-01T00:00:00Z: Created task", "- 2026-01-01T00:00:00Z: Created task\n- 2026-01-02T00:00:00Z: State changed from TODO to DONE [by a@host]",
		"updated_at: 2026-01-01T00:00:00Z", "updated_at: 2026-01-02T00:00:00Z")
	b := edit(mergeBase,
		"state: TODO", "state: BEGUN",
		"priority: 2", "priority: 3",
		"title: the base title", "title: a title from b",
		"# the base title", "# a title from b",
		"The last line of the problem.", "The last line, as b rewrote it.",
		"  - one\n", "",
		"- [x] second item", "- [ ] second item\n- [ ] an item b added",
		"- 2026-01-01T00:00:02Z: a note that stays", "- 2026-01-01T00:00:02Z: a note that stays\n- 2026-01-03T00:00:00Z: a note from b",
		"- 2026-01-01T00:00:00Z: Created task", "- 2026-01-01T00:00:00Z: Created task\n- 2026-01-03T00:00:00Z: State changed from TODO to BEGUN [by b@host]",
		"updated_at: 2026-01-01T00:00:00Z", "updated_at: 2026-01-03T00:00:00Z")

	ab, ba := mustMerge(t, mergeBase, a, b), mustMerge(t, mergeBase, b, a)
	if string(ab.Text) != string(ba.Text) {
		t.Fatalf("the merge depends on the side:\nours=a:\n%s\nours=b:\n%s", ab.Text, ba.Text)
	}
	text := string(ab.Text)
	if len(ab.Conflicts) != 0 || hasConflictMarkers(text) {
		t.Fatalf("different lines of one section merge without a conflict: %v\n%s", ab.Conflicts, text)
	}
	for _, want := range []string{
		// b acted later, so its values stand where both changed a field
		"state: BEGUN", "priority: 3", "title: a title from b", "# a title from b",
		"Merge: state DONE (set by a@host) overruled by BEGUN [by merge]",
		"Merge: priority 1 (set by a@host) overruled by 3 [by merge]",
		"Merge: title a title from a (set by a@host) overruled by a title from b [by merge]",
		// prose: both edits, to different lines
		"The first line, as a rewrote it.", "The last line, as b rewrote it.", "A middle line nobody touches.",
		// sets: a's add and b's remove both stand
		"- two", "- from-a", "- kdepaa",
		// acceptance: a's tick, b's untick, b's new item
		"- [x] first item", "- [ ] second item", "- [ ] an item b added",
		// notes: a's removal, b's addition
		"a note that stays", "a note from b",
		"updated_at: 2026-01-03T00:00:00Z",
		"id: 7", "key: kaaaab",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the merge should hold %q:\n%s", want, text)
		}
	}
	for _, gone := range []string{"- one\n", "a note that will be removed"} {
		if strings.Contains(text, gone) {
			t.Errorf("what one side removed should be gone (%q):\n%s", gone, text)
		}
	}

	// merging the result with either side again changes nothing more
	again := mustMerge(t, a, text, a)
	if string(again.Text) != text {
		t.Errorf("merging a side that is already in the result changed it:\n%s", again.Text)
	}
}

// One side changed nothing: the result is the other side, and no clash is
// invented. A ticket added on both sides (no ancestor) keeps everything.
func TestMergeTicketOneSidedAndNoAncestor(t *testing.T) {
	changed := edit(mergeBase, "state: TODO", "state: BEGUN",
		"- 2026-01-01T00:00:00Z: Created task", "- 2026-01-01T00:00:00Z: Created task\n- 2026-01-02T00:00:00Z: State changed from TODO to BEGUN [by a@host]")
	res := mustMerge(t, mergeBase, mergeBase, changed)
	if len(res.Overruled) != 0 || !strings.Contains(string(res.Text), "state: BEGUN") || strings.Contains(string(res.Text), "Merge:") {
		t.Fatalf("a change on one side simply stands: %v\n%s", res.Overruled, res.Text)
	}

	a := edit(mergeBase, "- 2026-01-01T00:00:02Z: a note that stays", "- 2026-01-01T00:00:02Z: a note that stays\n- 2026-01-04T00:00:00Z: only in a")
	b := edit(mergeBase, "- 2026-01-01T00:00:02Z: a note that stays", "- 2026-01-01T00:00:02Z: a note that stays\n- 2026-01-05T00:00:00Z: only in b")
	both := mustMerge(t, "", a, b)
	for _, want := range []string{"only in a", "only in b", "a note that will be removed", "- [ ] first item"} {
		if !strings.Contains(string(both.Text), want) {
			t.Errorf("with no ancestor nothing is dropped (%q):\n%s", want, both.Text)
		}
	}

	// two different tasks under one file name are not merged into one
	other := edit(mergeBase, "key: kaaaab", "key: kzzzzz")
	if _, err := mergeTicket(nil, []byte(mergeBase), []byte(other)); err == nil {
		t.Error("two different tasks must not be merged into one")
	}
}

// The driver is set up by `pin hooks install` in the clone's own git
// settings and taken down by uninstall. Nothing tracked is written, and
// settings that are not pin's are left alone.
func TestHooksInstallSetsUpTheMergeDriver(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice")
	attrs := filepath.Join(cs.dir("alice"), ".git", "info", "attributes")
	os.MkdirAll(filepath.Dir(attrs), 0755)
	os.WriteFile(attrs, []byte("*.png binary\n"), 0644)
	cs.git("alice", "config", "merge.pin.recursive", "text")

	out := cs.pin("alice", "hooks", "install", "--pin", pinBin)
	if !strings.Contains(out, "Installed merge driver") {
		t.Fatalf("install should set the driver up:\n%s", out)
	}
	cs.pin("alice", "hooks", "install", "--pin", pinBin)
	raw, _ := os.ReadFile(attrs)
	if n := strings.Count(string(raw), "tasks/**/*.md merge=pin\n"); n != 2 || !strings.Contains(string(raw), "*.png binary") {
		t.Errorf("the routing lines should be written once, beside what was there:\n%s", raw)
	}
	if status := cs.git("alice", "status", "--porcelain"); strings.Contains(status, "gitattributes") {
		t.Errorf("install must not write a tracked attributes file:\n%s", status)
	}
	if driver := cs.git("alice", "config", "--get", "merge.pin.driver"); !strings.Contains(driver, "merge-file %O %A %B %P") {
		t.Errorf("the driver should be in the clone's config: %q", driver)
	}
	if out := cs.pin("alice", "hooks"); !strings.Contains(out, "Merge driver installed") {
		t.Errorf("pin hooks should report the driver:\n%s", out)
	}

	cs.pin("alice", "hooks", "uninstall")
	if _, err := cs.gitTry("alice", "config", "--get", "merge.pin.driver"); err == nil {
		t.Error("uninstall should remove the driver from the clone's config")
	}
	if kept := strings.TrimSpace(cs.git("alice", "config", "--get", "merge.pin.recursive")); kept != "text" {
		t.Errorf("uninstall removed a setting that was not pin's: %q", kept)
	}
	if raw, _ := os.ReadFile(attrs); string(raw) != "*.png binary\n" {
		t.Errorf("uninstall should leave the attributes file as it found it:\n%q", raw)
	}

	// a driver of that name that someone else set up is not overwritten
	cs.git("alice", "config", "merge.pin.driver", "my-own-tool %A")
	out = cs.pin("alice", "hooks", "install", "--pin", pinBin)
	if got := strings.TrimSpace(cs.git("alice", "config", "--get", "merge.pin.driver")); got != "my-own-tool %A" || !strings.Contains(out, "not pin's") {
		t.Errorf("a foreign merge driver must be left alone and said so: %q\n%s", got, out)
	}
	cs.pin("alice", "hooks", "uninstall")
	if got := strings.TrimSpace(cs.git("alice", "config", "--get", "merge.pin.driver")); got != "my-own-tool %A" {
		t.Errorf("uninstall removed a driver that was not pin's: %q", got)
	}
}

// What the adversarial review of pin #60 found (2026-11-30), a test each.

// Every .md under tasks/ is routed to the driver, and not every one is a
// ticket. A README is merged as git would merge it, and nothing is lost.
func TestDriverLeavesNonTicketsToGit(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice", "bob")
	readme := "# How we use tickets\n\nline one\n\nline two\n\nline three\n"
	os.MkdirAll(filepath.Join(cs.dir("alice"), "tasks"), 0755)
	os.WriteFile(filepath.Join(cs.dir("alice"), "tasks", "README.md"), []byte(readme), 0644)
	cs.commitAll("alice", "a readme")
	cs.push("alice")
	cs.pullMerge("bob")
	cs.pin("bob", "hooks", "install", "--pin", pinBin)

	os.WriteFile(filepath.Join(cs.dir("alice"), "tasks", "README.md"), []byte(strings.Replace(readme, "line one", "line one, from alice", 1)), 0644)
	cs.commitAll("alice", "alice edits")
	cs.push("alice")
	os.WriteFile(filepath.Join(cs.dir("bob"), "tasks", "README.md"), []byte(strings.Replace(readme, "line three", "line three, from bob", 1)), 0644)
	cs.commitAll("bob", "bob edits")
	if out, err := cs.pullMerge("bob"); err != nil {
		t.Fatalf("two edits to different lines of a README should merge: %v\n%s", err, out)
	}
	got := cs.read("bob", "tasks/README.md")
	want := strings.Replace(strings.Replace(readme, "line one", "line one, from alice", 1), "line three", "line three, from bob", 1)
	if got != want {
		t.Fatalf("the README should be what git alone would make of it:\n%s", got)
	}
}

func TestMergeTicketRefusesWhatItWouldDamage(t *testing.T) {
	lenient := edit(mergeBase, "title: the base title", "title: Fix: the thing: now")
	crlf := strings.ReplaceAll(mergeBase, "\n", "\r\n")
	changed := edit(mergeBase, "priority: 2", "priority: 1")
	for name, bad := range map[string]string{
		"no frontmatter":         "# just a note\n\nsome text\n",
		"lenient frontmatter":    lenient,
		"CRLF line ends":         crlf,
		"unterminated":           "---\ntitle: x\nstate: TODO\n",
		"frontmatter, no ticket": "---\nlayout: post\n---\n\ntext\n",
	} {
		if _, err := mergeTicket([]byte(mergeBase), []byte(bad), []byte(changed)); err == nil {
			t.Errorf("%s: must be refused so git's own merge takes it", name)
		}
		if _, err := mergeTicket([]byte(mergeBase), []byte(changed), []byte(bad)); err == nil {
			t.Errorf("%s (other side): must be refused", name)
		}
	}
}

// awkwardBody holds what a naive section-and-list reader gets wrong.
const awkwardBody = `# A heading that is not the title

Some text above the sections.

## Problem

First problem.

` + "```" + `
## this is code, not a heading
- 2026-01-01T00:00:00Z: nor is this a log entry
` + "```" + `

## Acceptance

- plain item, no box
- [ ] same text
- [ ] same text
- [x] with a second line
  that continues it

## Notes

- 2026-01-01T00:00:05Z: a note with a paragraph

  second paragraph of the note
- bullet b inside the note
- bullet a inside the note
- 2026-01-01T00:00:06Z: an ordinary note

## Problem

A second section under the same heading.

## Log

- 2026-01-01T00:00:00Z: Created task
- 2026-01-01T00:00:09Z: zebra, written first
- 2026-01-01T00:00:09Z: apple, written second in the same second`

func awkwardTicket() string {
	return mergeBase[:strings.Index(mergeBase, "\n# the base title")] + "\n" + awkwardBody + "\n"
}

// A part neither side changed is carried over byte for byte: one side sets
// the state, the other the priority, and the body is exactly what it was.
func TestMergeLeavesUntouchedPartsExactlyAsTheyWere(t *testing.T) {
	base := awkwardTicket()
	a := edit(base, "state: TODO", "state: BEGUN")
	b := edit(base, "priority: 2", "priority: 1")
	res := mustMerge(t, base, a, b)
	bodyOf := func(s string) string { return s[strings.Index(s, "\n---\n")+5:] }
	if got, want := bodyOf(string(res.Text)), bodyOf(base); got != want {
		t.Fatalf("the body was rewritten though neither side touched it:\n--- got\n%s\n--- want\n%s", got, want)
	}
	if !strings.Contains(string(res.Text), "state: BEGUN") || !strings.Contains(string(res.Text), "priority: 1") {
		t.Errorf("both field changes should stand:\n%s", res.Text)
	}
}

// Where both sides did change a list, an entry is still everything that
// belongs to it: paragraphs and bullets inside a note stay in it and in
// order, repeated items stay repeated, a plain item is not given a box, and
// entries of one second keep the order they were written in.
func TestMergeOfListsKeepsEntriesWhole(t *testing.T) {
	base := awkwardTicket()
	a := edit(base,
		"- 2026-01-01T00:00:06Z: an ordinary note", "- 2026-01-01T00:00:06Z: an ordinary note\n- 2026-01-02T00:00:00Z: a note from a\n\n  with its own second paragraph\n- and a bullet",
		"- [ ] same text\n- [ ] same text", "- [x] same text\n- [ ] same text",
		"apple, written second in the same second", "apple, written second in the same second\n- 2026-01-02T00:00:00Z: State changed from TODO to BEGUN [by a@host]",
		"state: TODO", "state: BEGUN")
	b := edit(base,
		"- 2026-01-01T00:00:06Z: an ordinary note", "- 2026-01-01T00:00:06Z: an ordinary note\n- 2026-01-03T00:00:00Z: a note from b",
		"- [x] with a second line\n  that continues it", "- [x] with a second line\n  that continues it\n- [ ] an item from b",
		"apple, written second in the same second", "apple, written second in the same second\n- 2026-01-03T00:00:00Z: Priority changed from 2 to 1 [by b@host]",
		"priority: 2", "priority: 1")
	ab, ba := mustMerge(t, base, a, b), mustMerge(t, base, b, a)
	if string(ab.Text) != string(ba.Text) {
		t.Fatalf("the merge depends on the side:\n%s\n---\n%s", ab.Text, ba.Text)
	}
	text := string(ab.Text)
	for _, want := range []string{
		"- 2026-01-01T00:00:05Z: a note with a paragraph\n\n  second paragraph of the note\n- bullet b inside the note\n- bullet a inside the note\n- 2026-01-01T00:00:06Z: an ordinary note\n- 2026-01-02T00:00:00Z: a note from a\n\n  with its own second paragraph\n- and a bullet\n- 2026-01-03T00:00:00Z: a note from b",
		"- plain item, no box\n- [x] same text\n- [ ] same text\n- [x] with a second line\n  that continues it\n- [ ] an item from b",
		"zebra, written first\n- 2026-01-01T00:00:09Z: apple, written second in the same second\n- 2026-01-02T00:00:00Z: State changed",
		"A second section under the same heading.",
		"## this is code, not a heading",
		"# A heading that is not the title",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the merge should hold, intact:\n%s\n--- in:\n%s", want, text)
		}
	}
	if strings.Count(text, "First problem.") != 1 || strings.Count(text, "## Problem") != 2 {
		t.Errorf("two sections under one heading must stay two, each with its own text:\n%s", text)
	}
}

// Both sides add to every set and add a section: still the same bytes
// whichever side merges, and merging either parent in again adds nothing.
func TestMergeIsSymmetricWhenBothSidesAdd(t *testing.T) {
	a := edit(mergeBase,
		"  - two\n", "  - two\n  - from-a\n",
		"  - kdepaa\n", "  - kdepaa\n  - kdepab\n",
		"- [x] second item", "- [x] second item\n- [ ] an item from a",
		"## Notes", "## Risks\n\nA risk a wrote down.\n\n## Notes",
		"- 2026-01-01T00:00:00Z: Created task", "- 2026-01-01T00:00:00Z: Created task\n- 2026-01-02T00:00:00Z: State changed from TODO to DONE [by a@host]",
		"state: TODO", "state: DONE")
	b := edit(mergeBase,
		"  - two\n", "  - two\n  - from-b\n",
		"  - kdepaa\n", "  - kdepaa\n  - kdepac\n",
		"- [x] second item", "- [x] second item\n- [ ] an item from b",
		"## Notes", "## Open questions\n\nA question b asked.\n\n## Notes",
		"- 2026-01-01T00:00:00Z: Created task", "- 2026-01-01T00:00:00Z: Created task\n- 2026-01-03T00:00:00Z: State changed from TODO to BEGUN [by b@host]",
		"state: TODO", "state: BEGUN")
	ab, ba := mustMerge(t, mergeBase, a, b), mustMerge(t, mergeBase, b, a)
	if string(ab.Text) != string(ba.Text) {
		t.Fatalf("the merge depends on the side:\nours=a:\n%s\nours=b:\n%s", ab.Text, ba.Text)
	}
	text := string(ab.Text)
	for _, want := range []string{"- from-a", "- from-b", "- kdepab", "- kdepac", "an item from a", "an item from b", "A risk a wrote down.", "A question b asked."} {
		if !strings.Contains(text, want) {
			t.Errorf("both sides' additions should stand (%q):\n%s", want, text)
		}
	}
	for name, parent := range map[string]string{"a": a, "b": b} {
		if again := mustMerge(t, mergeBase, text, parent); string(again.Text) != text {
			t.Errorf("merging %s in again changed the result:\n%s", name, again.Text)
		}
	}

	// one side migrated the task to a key name, the other did not: the
	// shared number does not come back, whichever side merges
	migrated := edit(mergeBase, "id: 7\nkey: kaaaab", "key: kaaaab\nlegacy_id: 7")
	begun := edit(mergeBase, "state: TODO", "state: BEGUN")
	one, two := mustMerge(t, mergeBase, migrated, begun), mustMerge(t, mergeBase, begun, migrated)
	if string(one.Text) != string(two.Text) || strings.HasPrefix(string(one.Text), "---\nid:") || !strings.Contains(string(one.Text), "legacy_id: 7") {
		t.Errorf("a migrated task must stay migrated in both directions:\n%s\n---\n%s", one.Text, two.Text)
	}
}

// A field both sides changed goes to whoever changed that field later, not
// to whoever touched the ticket last for some other reason. And an item one
// side removed while the other ticked it is kept: a tick is work.
func TestClashGoesToTheLaterChangeOfThatField(t *testing.T) {
	a := edit(mergeBase, "state: TODO", "state: DONE",
		"- 2026-01-01T00:00:00Z: Created task", "- 2026-01-01T00:00:00Z: Created task\n- 2026-01-01T06:00:00Z: State changed from TODO to DONE [by alice@host]")
	b := edit(mergeBase, "state: TODO", "state: BEGUN", "priority: 2", "priority: 1",
		"- 2026-01-01T00:00:00Z: Created task", "- 2026-01-01T00:00:00Z: Created task\n- 2026-01-01T05:00:00Z: State changed from TODO to BEGUN [by bob@host]\n- 2026-01-01T07:00:00Z: Priority changed from 2 to 1 [by carol@host]")
	text := string(mustMerge(t, mergeBase, a, b).Text)
	if !strings.Contains(text, "state: DONE") || !strings.Contains(text, "Merge: state BEGUN (set by bob@host) overruled by DONE [by merge]") {
		t.Fatalf("alice set the state later than bob did; a later change of priority by someone else does not count:\n%s", text)
	}
	if !strings.Contains(text, "priority: 1") {
		t.Errorf("the priority change stands on its own:\n%s", text)
	}

	removed := edit(mergeBase, "- [ ] first item\n", "")
	ticked := edit(mergeBase, "- [ ] first item", "- [x] first item")
	if got := string(mustMerge(t, mergeBase, removed, ticked).Text); !strings.Contains(got, "- [x] first item") {
		t.Errorf("an item one side removed and the other ticked should be kept, ticked:\n%s", got)
	}
	untouched := mergeBase
	if got := string(mustMerge(t, mergeBase, removed, untouched).Text); strings.Contains(got, "first item") {
		t.Errorf("an item one side removed and the other left alone is gone:\n%s", got)
	}
}

func TestTicketScopeAndConflictMarkers(t *testing.T) {
	top := t.TempDir()
	for _, dir := range []string{"my tasks/proj/.punchlist", "my tasks/proj/tasks", "subtasks/x/tasks", ".punchlist", "tasks/private"} {
		os.MkdirAll(filepath.Join(top, filepath.FromSlash(dir)), 0755)
	}
	for path, want := range map[string]string{
		"my tasks/proj/tasks/001-a.md": "my tasks/proj",
		"tasks/private/kaaaab-x.md":    "",
		"tasks/001-a.md":               "",
	} {
		if scope, ok := ticketScope(top, path); !ok || scope != want {
			t.Errorf("%s should belong to scope %q, got %q (%v)", path, want, scope, ok)
		}
	}
	if _, ok := ticketScope(top, "subtasks/x/tasks/001-a.md"); ok {
		t.Error("a tasks/ folder with no .punchlist beside it is not a scope")
	}

	quoted := "text\n\n```\n<<<<<<< ours\na\n=======\nb\n>>>>>>> theirs\n```\n"
	if hasConflictMarkers(quoted) {
		t.Error("markers quoted in a code block are not a conflict")
	}
	if !hasConflictMarkers("text\n<<<<<<< one side\na\n=======\nb\n>>>>>>> other side\n") {
		t.Error("real markers should be seen")
	}
}

// pin resolve rebuilds from git's three versions, which would throw away a
// conflict already settled by hand. A working file without markers is left
// alone unless --force.
func TestResolveDoesNotOverwriteAHandEdit(t *testing.T) {
	cs := newCloneSet(t, "alice", "bob")
	rel := sharedTicket(cs)
	cs.as("alice", "done", "1")
	cs.commitAll("alice", "alice")
	cs.push("alice")
	later()
	cs.as("bob", "begun", "1")
	cs.commitAll("bob", "bob")
	if _, err := cs.pullMerge("bob"); err == nil {
		t.Fatal("the fixture should conflict without the driver")
	}
	byHand := strings.Replace(cs.read("alice", rel), "state: DONE", "state: BLOCK", 1)
	path := filepath.Join(cs.dir("bob"), rel)
	os.WriteFile(path, []byte(byHand), 0644)

	out, ok := cs.pinTry("bob", "resolve")
	if ok || !strings.Contains(out, "already edited by hand") {
		t.Fatalf("pin resolve should leave a hand-edited file and say so:\n%s", out)
	}
	if got, _ := os.ReadFile(path); string(got) != byHand {
		t.Fatal("pin resolve overwrote a file that had been edited by hand")
	}
	cs.pin("bob", "resolve", "--force")
	if got, _ := os.ReadFile(path); string(got) == byHand || !strings.Contains(string(got), "overruled by") {
		t.Fatalf("--force should rebuild it from the three versions:\n%s", got)
	}
}

// What the second review pass on pin #60 found.

// `pin pri` and `pin due` write their own log lines; the merge has to read
// them to know who changed that field later, and they now name their actor.
func TestPriorityClashReadsTheRealLogLine(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.as("alice", "todo", "a task", "pri:3")
	cs.as("alice", "pri", "1", "2")
	cs.as("alice", "due", "1", "2030-01-01")
	raw := cs.read("alice", oneTicket(cs, "alice", "a-task"))
	for _, want := range []string{"priority changed from 3 to 2 [by alice@test]", "added due date"} {
		if !strings.Contains(raw, want) {
			t.Fatalf("pin pri and pin due should log who made the change (%q):\n%s", want, raw)
		}
	}
	if strings.Count(raw, "[by alice@test]") < 3 {
		t.Errorf("create, pri and due should each name the actor:\n%s", raw)
	}

	a := edit(mergeBase, "priority: 2", "priority: 5",
		"- 2026-01-01T00:00:00Z: Created task", "- 2026-01-01T00:00:00Z: Created task\n- 2026-01-01T06:00:00Z: priority set to 5 [by alice@host]")
	b := edit(mergeBase, "priority: 2", "priority: 3", "state: TODO", "state: BEGUN",
		"- 2026-01-01T00:00:00Z: Created task", "- 2026-01-01T00:00:00Z: Created task\n- 2026-01-01T05:00:00Z: priority set to 3 [by bob@host]\n- 2026-01-01T07:00:00Z: State changed from TODO to BEGUN [by bob@host]")
	text := string(mustMerge(t, mergeBase, a, b).Text)
	if !strings.Contains(text, "priority: 5") || !strings.Contains(text, "Merge: priority 3 (set by bob@host) overruled by 5 [by merge]") {
		t.Fatalf("alice set the priority later than bob did:\n%s", text)
	}
}

// Log lines pasted into a code block inside a note belong to that note. And
// a fence left open on one side must not swallow the sections after it.
func TestMergeRespectsCodeBlocksInsideEntries(t *testing.T) {
	quoted := "- 2026-01-01T00:00:02Z: a note that stays\n- 2026-01-01T00:00:03Z: pasted log below\n\n  ```\n- 2026-11-01T00:00:00Z: old quoted line\n- 2036-12-25T00:00:00Z: future quoted line\n  ```"
	base := edit(mergeBase, "- 2026-01-01T00:00:02Z: a note that stays", quoted)
	a := edit(base, "  ```\n\n## Log", "  ```\n- 2026-01-02T00:00:00Z: a note from a\n\n## Log")
	b := edit(base, "  ```\n\n## Log", "  ```\n- 2026-01-03T00:00:00Z: a note from b\n\n## Log")
	text := string(mustMerge(t, base, a, b).Text)
	want := "- 2026-01-01T00:00:03Z: pasted log below\n\n  ```\n- 2026-11-01T00:00:00Z: old quoted line\n- 2036-12-25T00:00:00Z: future quoted line\n  ```\n- 2026-01-02T00:00:00Z: a note from a\n- 2026-01-03T00:00:00Z: a note from b"
	if !strings.Contains(text, want) {
		t.Fatalf("the quoted lines should stay inside their note, and new notes after it:\n%s", text)
	}

	// one side leaves a fence open in the Problem section
	open := edit(mergeBase, "The first line of the problem.", "The first line of the problem.\n```\nsome code with no closing fence",
		"- 2026-01-01T00:00:00Z: Created task", "- 2026-01-01T00:00:00Z: Created task\n- 2026-01-02T00:00:00Z: State changed from TODO to BEGUN [by a@host]",
		"state: TODO", "state: BEGUN")
	other := edit(mergeBase, "- [ ] first item", "- [x] first item",
		"- 2026-01-01T00:00:00Z: Created task", "- 2026-01-01T00:00:00Z: Created task\n- 2026-01-03T00:00:00Z: priority set to 1 [by b@host]",
		"priority: 2", "priority: 1")
	got := string(mustMerge(t, mergeBase, open, other).Text)
	for _, heading := range []string{"## Problem", "## Acceptance", "## Notes", "## Log"} {
		if n := strings.Count(got, "\n"+heading+"\n"); n != 1 {
			t.Errorf("%s should appear once, found %d:\n%s", heading, n, got)
		}
	}
	if !strings.Contains(got, "- [x] first item") || !strings.Contains(got, "some code with no closing fence") || !strings.Contains(got, "priority set to 1") {
		t.Errorf("both sides' changes should be there:\n%s", got)
	}
}

// Two changes of one field logged in the same second: the answer must not
// change when the result is merged with a parent again, and must not blame
// the wrong person.
func TestSameSecondClashIsStableOnRemerge(t *testing.T) {
	a := edit(mergeBase, "state: TODO", "state: BEGUN", "title: the base title", "title: Zzz", "# the base title", "# Zzz",
		"- 2026-01-01T00:00:00Z: Created task", "- 2026-01-01T00:00:00Z: Created task\n- 2026-01-01T06:00:00Z: State changed from TODO to BEGUN [by alice@x]")
	b := edit(mergeBase, "state: TODO", "state: DONE",
		"- 2026-01-01T00:00:00Z: Created task", "- 2026-01-01T00:00:00Z: Created task\n- 2026-01-01T06:00:00Z: State changed from TODO to DONE [by bob@x]")
	m := string(mustMerge(t, mergeBase, a, b).Text)
	if again := string(mustMerge(t, mergeBase, b, a).Text); again != m {
		t.Fatalf("the merge depends on the side:\n%s\n---\n%s", m, again)
	}
	for name, parent := range map[string]string{"alice": a, "bob": b} {
		if again := string(mustMerge(t, mergeBase, m, parent).Text); again != m {
			t.Errorf("merging %s in again changed the result:\n--- first\n%s\n--- again\n%s", name, m, again)
		}
	}
	if strings.Count(m, "overruled by") != 1 {
		t.Errorf("one clash, one record:\n%s", m)
	}
}

// Ticking a sub-item under an acceptance item, or the item itself, does not
// make it a second item.
func TestAcceptanceItemWithSubItemsStaysOne(t *testing.T) {
	base := edit(mergeBase, "- [ ] first item", "- [ ] first item\n  - [ ] sub one\n  - [ ] sub two")
	a := edit(base, "  - [ ] sub one", "  - [x] sub one")
	b := edit(base, "- [ ] first item", "- [x] first item")
	text := string(mustMerge(t, base, a, b).Text)
	if strings.Count(text, "first item") != 1 || !strings.Contains(text, "- [x] first item\n  - [x] sub one\n  - [ ] sub two") {
		t.Fatalf("the item should appear once, with both ticks:\n%s", text)
	}
}

// The driver is routed every .md under any tasks/ folder. One that is not in
// a pin scope is someone else's file, whatever its front matter looks like,
// and must come out as git alone would leave it.
func TestDriverLeavesMarkdownOutsideAScopeToGit(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice", "bob")
	page := "---\ntitle: a page\nstate: draft\nid: 4\ncreated_at: 2026-01-01T00:00:00Z\nlayout: post # a comment\n---\n\nline one\n\nline two\n\nline three\n"
	dir := filepath.Join(cs.dir("alice"), "docs", "tasks")
	os.MkdirAll(dir, 0755)
	os.WriteFile(filepath.Join(dir, "page.md"), []byte(page), 0644)
	cs.commitAll("alice", "a page")
	cs.push("alice")
	cs.pullMerge("bob")
	cs.pin("bob", "hooks", "install", "--pin", pinBin)

	os.WriteFile(filepath.Join(dir, "page.md"), []byte(strings.Replace(page, "line one", "line one, alice", 1)), 0644)
	cs.commitAll("alice", "alice")
	cs.push("alice")
	bobPage := filepath.Join(cs.dir("bob"), "docs", "tasks", "page.md")
	os.WriteFile(bobPage, []byte(strings.Replace(page, "line three", "line three, bob", 1)), 0644)
	cs.commitAll("bob", "bob")
	if out, err := cs.pullMerge("bob"); err != nil {
		t.Fatalf("the page should merge as plain text: %v\n%s", err, out)
	}
	want := strings.Replace(strings.Replace(page, "line one", "line one, alice", 1), "line three", "line three, bob", 1)
	if got, _ := os.ReadFile(bobPage); string(got) != want {
		t.Fatalf("a file outside any pin scope must come out as git alone would leave it:\n%s", got)
	}
}

// What the third review pass on pin #60 found.
func TestThirdPassEdges(t *testing.T) {
	// one side deletes an item; the other ticks a sub-item under it and adds
	// a line: that work must not vanish with the item
	base := edit(mergeBase, "- [ ] first item", "- [ ] first item\n  - [ ] sub one\n  - [ ] sub two")
	removed := edit(base, "- [ ] first item\n  - [ ] sub one\n  - [ ] sub two\n", "")
	worked := edit(base, "  - [ ] sub one", "  - [x] sub one\n    measured: 40 ms")
	if got := string(mustMerge(t, base, removed, worked).Text); !strings.Contains(got, "- [ ] first item\n  - [x] sub one\n    measured: 40 ms") {
		t.Errorf("an item one side removed while the other worked under it should be kept:\n%s", got)
	}

	// a meta key both sides set in the same second: the same answer when the
	// result is merged with a parent again
	a := edit(mergeBase, "created_at:", "meta:\n  k: alice\ncreated_at:",
		"- 2026-01-01T00:00:00Z: Created task", "- 2026-01-01T00:00:00Z: Created task\n- 2026-01-01T06:00:00Z: meta set [by alice@x]")
	b := edit(mergeBase, "created_at:", "meta:\n  k: bob\ncreated_at:",
		"- 2026-01-01T00:00:00Z: Created task", "- 2026-01-01T00:00:00Z: Created task\n- 2026-01-01T06:00:00Z: meta set [by bob@x]")
	m := string(mustMerge(t, mergeBase, a, b).Text)
	for name, parent := range map[string]string{"alice": a, "bob": b} {
		if again := string(mustMerge(t, mergeBase, m, parent).Text); again != m {
			t.Errorf("merging %s in again changed a meta value:\n%s\n---\n%s", name, m, again)
		}
	}

	// one side swaps a tag, the other adds one: the order holds on re-merge
	swapped := edit(mergeBase, "  - two\n", "  - quux\n")
	addedTag := edit(mergeBase, "  - two\n", "  - two\n  - wibble\n")
	m = string(mustMerge(t, mergeBase, swapped, addedTag).Text)
	if !strings.Contains(m, "tags:\n  - one\n  - quux\n  - wibble\n") {
		t.Errorf("the swap and the add should both stand, the base's order first:\n%s", m)
	}
	for name, parent := range map[string]string{"swapped": swapped, "added": addedTag} {
		if again := string(mustMerge(t, mergeBase, m, parent).Text); again != m {
			t.Errorf("merging %s in again reordered the tags:\n%s\n---\n%s", name, m, again)
		}
	}
}
