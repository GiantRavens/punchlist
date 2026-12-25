package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"punchlist/task"
)

var lsRow = regexp.MustCompile(`(?m)^\s*(\d+) \S+ (.+?)(?: pri:| due:| \{| \[private\]|$)`)

// numbersByTitle reads `pin ls` in a clone into title -> number.
func numbersByTitle(cs *cloneSet, name string) map[string]int {
	cs.t.Helper()
	var rows []struct {
		ID    int    `json:"id"`
		Title string `json:"title"`
	}
	if err := json.Unmarshal([]byte(cs.pin(name, "ls", "--json")), &rows); err != nil {
		cs.t.Fatal(err)
	}
	out := map[string]int{}
	for _, r := range rows {
		out[r.Title] = r.ID
	}
	return out
}

// pin #58 acceptance 2: two clones create while apart and merge. Both tasks
// survive under distinct keys, nothing under .punchlist/ conflicts even
// though they created different counts, and neither clone's own numbers move.
func TestTwoClonesLocalNumbersNeverCollide(t *testing.T) {
	cs := newCloneSet(t, "alice", "bob")
	// the scope is switched once, upstream, before the two part ways
	cs.pin("alice", "keys", "local")
	cs.commitAll("alice", "local numbers")
	cs.push("alice")
	if out, err := cs.pullMerge("bob"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}

	cs.pin("alice", "todo", "alice one")
	cs.pin("alice", "todo", "alice two")
	cs.commitAll("alice", "alice: two tasks")
	cs.pin("bob", "todo", "bob one")
	cs.commitAll("bob", "bob: one task")

	aliceBefore := numbersByTitle(cs, "alice")
	bobBefore := numbersByTitle(cs, "bob")
	if aliceBefore["alice one"] != 1 || aliceBefore["alice two"] != 2 || bobBefore["bob one"] != 1 {
		t.Fatalf("each clone numbers from 1: alice %v bob %v", aliceBefore, bobBefore)
	}

	cs.push("alice")
	if out, err := cs.pullMerge("bob"); err != nil {
		t.Fatalf("a merge of creates made apart must be clean: %v\n%s", err, out)
	}
	cs.push("bob")
	if out, err := cs.pullMerge("alice"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}

	for _, name := range []string{"alice", "bob"} {
		if got := slugsOf(cs.taskFiles(name)); strings.Join(got, " ") != "alice-one alice-two bob-one" {
			t.Fatalf("%s: all three tasks should survive, got %v", name, got)
		}
		if status := cs.git(name, "status", "--porcelain"); status != "" {
			t.Fatalf("%s: reading tasks must not dirty the tree (the index is not tracked):\n%s", name, status)
		}
		if out := cs.pin(name, "doctor"); !strings.Contains(out, "all clean") {
			t.Fatalf("%s: doctor after merge:\n%s", name, out)
		}
	}
	aliceAfter := numbersByTitle(cs, "alice")
	bobAfter := numbersByTitle(cs, "bob")
	if aliceAfter["alice one"] != 1 || aliceAfter["alice two"] != 2 || aliceAfter["bob one"] != 3 {
		t.Fatalf("alice's numbers moved, or bob's task was not appended: %v", aliceAfter)
	}
	if bobAfter["bob one"] != 1 || bobAfter["alice one"] != 2 || bobAfter["alice two"] != 3 {
		t.Fatalf("bob's number moved, or alice's tasks were not appended in age order: %v", bobAfter)
	}

	// the same task has different numbers in the two clones and one key in both
	keyIn := func(name string) string {
		return strings.SplitN(filepath.Base(fileWithSlug(cs, name, "bob-one")), "-", 2)[0]
	}
	if keyIn("alice") != keyIn("bob") {
		t.Fatal("a task's key must be the same in every clone")
	}
	if out := cs.pin("alice", "show", keyIn("alice")); !strings.Contains(out, "ID: 3") || !strings.Contains(out, "bob one") {
		t.Fatalf("alice: the key should reach bob's task as her 3:\n%s", out)
	}
	if out := cs.pin("bob", "show", "1"); !strings.Contains(out, "bob one") {
		t.Fatalf("bob: his 1 is still his task:\n%s", out)
	}

	// no number was ever written into a shared file, and the tracked counter
	// was never touched
	for _, f := range cs.taskFiles("alice") {
		if regexp.MustCompile(`(?m)^id:`).MatchString(cs.read("alice", "tasks/"+f)) {
			t.Fatalf("%s holds a number; numbers are local", f)
		}
	}
	if log := cs.gitIn(cs.remote, "log", "--format=%s", "main", "--", ".punchlist/config.yaml"); strings.Count(strings.TrimSpace(log), "\n") != 0 {
		t.Fatalf("config.yaml changed after init; creates must not touch it:\n%s", log)
	}
	if tracked := cs.git("alice", "ls-files", ".punchlist/local"); tracked != "" {
		t.Fatalf("the local index was committed: %s", tracked)
	}
}

// Every by-number command works on a task named by key, and none of them
// writes the local number into the file.
func TestCommandsWorkOnKeyNamedTasks(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "keys", "local")
	out := cs.pin("alice", "todo", "named by key", "pri:2")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if last := lines[len(lines)-1]; !strings.HasPrefix(last, "Created task 1: ") {
		t.Fatalf("the Created line keeps its shape and stays last: %q", last)
	}
	for _, args := range [][]string{
		{"begun", "1"}, {"note", "1", "a note"}, {"pri", "1", "3"}, {"tag", "1", "alpha"},
		{"acceptance", "add", "1", "it works"}, {"check", "1", "1"},
		{"section", "set", "1", "Problem", "stated"}, {"due", "1", "2030-01-01"}, {"meta", "1", "k=v"},
		{"done", "1"},
	} {
		cs.pin("alice", args...)
	}
	body := cs.read("alice", fileWithSlug(cs, "alice", "named-by-key"))
	for _, want := range []string{"state: DONE", "a note", "- [x] it works", "stated", "priority: 3", "alpha"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q after mutations by number", want)
		}
	}
	if regexp.MustCompile(`(?m)^id:`).MatchString(body) {
		t.Fatalf("a mutation wrote the local number into the shared file:\n%s", body)
	}
	if out := cs.pin("alice", "ls", "all"); !lsRow.MatchString(out) || !strings.Contains(out, "1 DONE named by key") {
		t.Fatalf("ls should show the local number:\n%s", out)
	}
	if out := cs.pin("alice", "search", "note"); !strings.Contains(out, "named by key") {
		t.Fatalf("search:\n%s", out)
	}
}

// Existing tasks keep their shared numbers when a scope starts sharing, and
// new numbers start above them. Sharing a ticket moves the file as it is.
func TestOlderTasksKeepTheirNumbers(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "todo", "old one")
	cs.pin("alice", "todo", "old two")
	cs.pin("alice", "share", "--init")
	cs.pin("alice", "todo", "new three")
	got := numbersByTitle(cs, "alice")
	if got["old one"] != 1 || got["old two"] != 2 || got["new three"] != 3 {
		t.Fatalf("numbers: %v", got)
	}
	cs.pin("alice", "share", "1", "3")
	files := strings.Join(cs.taskFiles("alice"), " ")
	if !strings.Contains(files, "001-old-one.md") || strings.Contains(files, "private/001") {
		t.Fatalf("the older task keeps its numbered name when shared: %s", files)
	}
	if regexp.MustCompile(`(?m)^id:`).MatchString(cs.read("alice", fileWithSlug(cs, "alice", "new-three"))) {
		t.Fatal("sharing a key-named ticket wrote its local number into the file")
	}
	if after := numbersByTitle(cs, "alice"); after["new three"] != 3 || after["old one"] != 1 {
		t.Fatalf("moving a ticket changed its number: %v", after)
	}
}

// pin #58 acceptance 3: depends:N on create stores the key of task N, and
// pin deps and pin ls --ready answer as they would with numbers.
func TestDependenciesAreStoredByKey(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "todo", "older groundwork") // a numbered task with a key
	cs.pin("alice", "keys", "local")
	cs.pin("alice", "todo", "the foundation")
	cs.pin("alice", "todo", "the walls", "depends:2")
	cs.pin("alice", "todo", "the roof", "depends:3,1")

	foundationKey := strings.SplitN(filepath.Base(fileWithSlug(cs, "alice", "the-foundation")), "-", 2)[0]
	walls := cs.read("alice", fileWithSlug(cs, "alice", "the-walls"))
	if !strings.Contains(walls, "depends_on_keys:") || !strings.Contains(walls, foundationKey) {
		t.Fatalf("depends:2 should store the key of task 2 (%s):\n%s", foundationKey, walls)
	}
	if regexp.MustCompile(`(?m)^depends_on:`).MatchString(walls) {
		t.Fatalf("a local number must not be stored as a dependency:\n%s", walls)
	}

	if out := cs.pin("alice", "deps", "4"); !strings.Contains(out, "depends on: 3, 1") && !strings.Contains(out, "depends on: 1, 3") {
		t.Fatalf("pin deps should give the dependencies as numbers:\n%s", out)
	}
	if out := cs.pin("alice", "deps", "2"); !strings.Contains(out, "the walls") {
		t.Fatalf("the reverse lookup should find the dependent:\n%s", out)
	}
	ready := cs.pin("alice", "ls", "--ready")
	if strings.Contains(ready, "the walls") || strings.Contains(ready, "the roof") || !strings.Contains(ready, "the foundation") {
		t.Fatalf("only tasks with every dependency DONE are ready:\n%s", ready)
	}
	cs.pin("alice", "done", "2")
	if ready := cs.pin("alice", "ls", "--ready"); !strings.Contains(ready, "the walls") || strings.Contains(ready, "the roof") {
		t.Fatalf("after the foundation is done the walls are ready and the roof is not:\n%s", ready)
	}
	// a key works as a dependency reference too, and nonsense is refused
	cs.pin("alice", "todo", "the garden", "depends:"+foundationKey)
	if out, ok := cs.pinTry("alice", "todo", "the moat", "depends:nosuch"); ok {
		t.Fatalf("an unknown dependency must be refused, not dropped:\n%s", out)
	}
	var rows []struct {
		Title string   `json:"title"`
		Deps  []int    `json:"depends_on"`
		Keys  []string `json:"depends_on_keys"`
	}
	json.Unmarshal([]byte(cs.pin("alice", "ls", "--json")), &rows)
	for _, r := range rows {
		if r.Title == "the walls" && (len(r.Deps) != 1 || r.Deps[0] != 2 || len(r.Keys) != 1) {
			t.Fatalf("--json should give depends_on as numbers and depends_on_keys as keys: %+v", r)
		}
	}
	if out := cs.pin("alice", "doctor"); !strings.Contains(out, "all clean") {
		t.Fatalf("doctor:\n%s", out)
	}
}

// pin #58 acceptance 4: a task removed upstream keeps its number here as a
// tombstone that pin show explains; the number is not reused.
func TestRemovedTaskLeavesATombstone(t *testing.T) {
	cs := newCloneSet(t, "alice", "bob")
	cs.pin("alice", "keys", "local")
	cs.pin("alice", "todo", "soon to be removed")
	cs.pin("alice", "todo", "stays")
	cs.commitAll("alice", "two tasks")
	cs.push("alice")
	if out, err := cs.pullMerge("bob"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := numbersByTitle(cs, "bob"); got["soon to be removed"] != 1 || got["stays"] != 2 {
		t.Fatalf("bob's numbers: %v", got)
	}

	cs.git("alice", "rm", "-q", fileWithSlug(cs, "alice", "soon-to-be-removed"))
	cs.git("alice", "commit", "-q", "-m", "drop a task")
	cs.push("alice")
	if out, err := cs.pullMerge("bob"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}

	oldStderr := os.Stderr
	r, w, _ := os.Pipe()
	os.Stderr = w
	_, ok := cs.pinTry("bob", "show", "1")
	w.Close()
	os.Stderr = oldStderr
	buf := make([]byte, 4096)
	n, _ := r.Read(buf)
	msg := string(buf[:n])
	if ok || !strings.Contains(msg, "no longer in this scope") || !strings.Contains(msg, "removed in commit") || !strings.Contains(msg, "drop a task") {
		t.Fatalf("pin show 1 should explain the tombstone and name the commit, got ok=%v: %q", ok, msg)
	}
	cs.pin("bob", "todo", "created after the removal")
	if got := numbersByTitle(cs, "bob"); got["created after the removal"] != 3 || got["stays"] != 2 {
		t.Fatalf("a tombstoned number must not be reused: %v", got)
	}
}

// One person's two machines carry the index between them with a file syncer.
// When both added to it while apart, the syncer leaves a conflict copy: it is
// merged, nothing is lost, and a number both gave out stays with this machine
// while the other machine's task takes a new one.
func TestIndexMergesASyncConflictCopy(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "keys", "local")
	cs.pin("alice", "todo", "made here")
	root := cs.dir("alice")
	hereKey := strings.SplitN(filepath.Base(fileWithSlug(cs, "alice", "made-here")), "-", 2)[0]

	// The other machine's index, as the syncer left it. It gave number 1 to
	// its own task kotham (whose file has not arrived here: only the index
	// did), and 7 to kghost. Neither key has a file in this checkout, so
	// nothing but the merge itself can place them.
	conflict := filepath.Join(root, ".punchlist", "local", "index.sync-conflict-20261130-101010-ABCDEFG")
	if err := os.WriteFile(conflict, []byte("1 kotham\n7 kghost\n"), 0644); err != nil {
		t.Fatal(err)
	}

	if got := numbersByTitle(cs, "alice"); got["made here"] != 1 {
		t.Fatalf("this machine's number must stand: %v", got)
	}
	if _, err := os.Stat(conflict); err == nil {
		t.Fatal("the conflict copy should be gone once merged")
	}
	index := cs.read("alice", ".punchlist/local/index")
	for _, want := range []string{"1 " + hereKey + "\n", "7 kghost\n", "8 kotham\n"} {
		if !strings.Contains(index, want) {
			t.Fatalf("merged index should hold %q (ours kept, theirs kept where free, the clash renumbered above both):\n%s", strings.TrimSpace(want), index)
		}
	}
	// 7 and 8 are spoken for, so the next number here is 9
	cs.pin("alice", "todo", "made after the merge")
	if after := numbersByTitle(cs, "alice"); after["made after the merge"] != 9 {
		t.Fatalf("numbers given out on the other machine must not be reused: %v", after)
	}
}

// Where tasks are numbered locally, a ticket that arrives by a pull sorts by
// its age, not by the (later) number this checkout gave it.
func TestListingOrdersByAgeWhereNumbersAreLocal(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "keys", "local")
	cs.pin("alice", "todo", "made here second")
	root := cs.dir("alice")
	older := "---\nkey: kolderx\ntitle: made elsewhere first\nstate: TODO\ncreated_at: 2020-01-01T00:00:00Z\nupdated_at: 2020-01-01T00:00:00Z\n---\n\n# made elsewhere first\n"
	if err := os.WriteFile(filepath.Join(root, "tasks", "kolderx-made-elsewhere-first.md"), []byte(older), 0644); err != nil {
		t.Fatal(err)
	}
	out := cs.pin("alice", "ls")
	first, second := strings.Index(out, "made elsewhere first"), strings.Index(out, "made here second")
	if first < 0 || second < 0 || first > second {
		t.Fatalf("the older ticket should list first though its number is higher:\n%s", out)
	}
	if got := numbersByTitle(cs, "alice"); got["made here second"] != 1 || got["made elsewhere first"] != 2 {
		t.Fatalf("numbers follow arrival, not age: %v", got)
	}
}

// A scope that never turned any of this on is untouched: numbered files, the
// counter in config.yaml, no index, no collab settings beyond keys.
func TestScopesWithSharedNumbersAreUnchanged(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	executeCommand("keys", "off")
	executeCommand("todo", "plain", "depends:1")
	tasksPath, _ := tasksDir()
	raw, err := os.ReadFile(filepath.Join(tasksPath, "001-plain.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), "---\nid: 1\ntitle: plain\n") || strings.Contains(string(raw), "depends_on_keys") {
		t.Fatalf("a plain scope's file changed shape:\n%s", raw)
	}
	root, _ := punchlistRoot()
	if _, err := os.Stat(indexPath(root)); err == nil {
		t.Fatal("a plain scope must not grow a local index")
	}
	executeCommand("note", "1", "rewritten")
	executeCommand("done", "1")
	if raw, _ := os.ReadFile(filepath.Join(tasksPath, "001-plain.md")); !strings.HasPrefix(string(raw), "---\nid: 1\ntitle: plain\nstate: DONE\n") {
		t.Fatalf("a rewrite changed a plain scope's file shape:\n%s", raw)
	}
	if cfg, _ := os.ReadFile(filepath.Join(root, ".punchlist", "config.yaml")); !strings.Contains(string(cfg), "next_id: 2") {
		t.Fatalf("a plain scope still counts in config.yaml:\n%s", cfg)
	}
}

// A committed index conflicts on the first merge and hands one clone's
// numbers to another. Switching local numbers on writes the ignore line, and
// doctor says so if the index is tracked or the line is lost.
func TestLocalIndexIsKeptOutOfGit(t *testing.T) {
	cs := newCloneSet(t, "alice")
	out := cs.pin("alice", "keys", "local")
	if !strings.Contains(out, "/.punchlist/local/") {
		t.Fatalf("pin keys local should say it added the ignore line:\n%s", out)
	}
	cs.pin("alice", "todo", "first")
	for _, p := range statusPaths(cs, "alice") {
		if strings.Contains(p, ".punchlist/local") {
			t.Fatalf("the index is a commit candidate: %s", p)
		}
	}
	if out := cs.pin("alice", "doctor"); !strings.Contains(out, "all clean") {
		t.Fatalf("doctor:\n%s", out)
	}

	root := cs.dir("alice")
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(""), 0644); err != nil {
		t.Fatal(err)
	}
	if out, _ := cs.pinTry("alice", "doctor"); !strings.Contains(out, "local_index_not_ignored") {
		t.Fatalf("doctor should flag a lost ignore line:\n%s", out)
	}
	cs.git("alice", "add", "-f", ".punchlist/local/index")
	if out, _ := cs.pinTry("alice", "doctor"); !strings.Contains(out, "local_index_tracked") {
		t.Fatalf("doctor should flag a tracked index:\n%s", out)
	}
	if findings, _ := stagedPrivatePaths(root); len(findings) != 1 {
		t.Fatalf("the commit guard should refuse the staged index: %v", findings)
	}

	// renumber and compact do not apply to a task named by key
	if out, ok := cs.pinTry("alice", "renumber", fileWithSlug(cs, "alice", "first")); ok {
		t.Fatalf("renumber must refuse a task with no shared number:\n%s", out)
	}
	if got := numbersByTitle(cs, "alice"); got["first"] != 1 {
		t.Fatalf("a refused renumber changed the number: %v", got)
	}
}

// captureStderr runs fn and returns what it wrote to stderr.
func captureStderr(fn func()) string {
	old := os.Stderr
	r, w, _ := os.Pipe()
	os.Stderr = w
	fn()
	w.Close()
	os.Stderr = old
	buf := make([]byte, 16384)
	n, _ := r.Read(buf)
	return string(buf[:n])
}

// Review finding 1: a numbered file that arrives (from a branch older than the
// switch) holding a number this checkout already gave out. Nothing is guessed,
// doctor names the repair, and the repair gives the file a key instead of
// another shared number.
func TestNumberedArrivalCollidingWithALocalNumberIsRepaired(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "keys", "local")
	cs.pin("alice", "todo", "made here") // local number 1
	root := cs.dir("alice")
	arrived := "---\nid: 1\ntitle: arrived numbered\nstate: TODO\ncreated_at: 2026-01-01T00:00:00Z\nupdated_at: 2026-01-01T00:00:00Z\n---\n\n# arrived numbered\n"
	needs := "---\nid: 2\ntitle: needs the arrival\nstate: TODO\ncreated_at: 2026-01-02T00:00:00Z\nupdated_at: 2026-01-02T00:00:00Z\ndepends_on:\n  - 1\n---\n\n# needs the arrival\n"
	os.WriteFile(filepath.Join(root, "tasks", "001-arrived-numbered.md"), []byte(arrived), 0644)
	os.WriteFile(filepath.Join(root, "tasks", "002-needs-the-arrival.md"), []byte(needs), 0644)

	msg := captureStderr(func() {
		if out, ok := cs.pinTry("alice", "done", "1"); ok {
			t.Fatalf("a number two tasks claim must not be acted on:\n%s", out)
		}
	})
	if !strings.Contains(msg, "ambiguous") || !strings.Contains(msg, "renumber --collisions") {
		t.Fatalf("the refusal should name the repair: %q", msg)
	}
	if out, _ := cs.pinTry("alice", "doctor"); !strings.Contains(out, "duplicate_id") {
		t.Fatalf("doctor should report the clash:\n%s", out)
	}

	out := cs.pin("alice", "renumber", "--collisions")
	if !strings.Contains(out, "Converted to a key-named task") {
		t.Fatalf("the repair should convert the numbered file:\n%s", out)
	}
	got := numbersByTitle(cs, "alice")
	if got["made here"] != 1 || got["arrived numbered"] <= 2 {
		t.Fatalf("this checkout's number stands and the arrival takes a new local one: %v", got)
	}
	arrivedFile := fileWithSlug(cs, "alice", "arrived-numbered")
	if leadingTaskID(filepath.Base(arrivedFile)) != 0 || regexp.MustCompile(`(?m)^id:`).MatchString(cs.read("alice", arrivedFile)) {
		t.Fatalf("the repaired file must be key-named and hold no number: %s", arrivedFile)
	}
	// the dependent meant the arrival, and still does
	dep := cs.read("alice", "tasks/002-needs-the-arrival.md")
	arrivedKey := strings.SplitN(filepath.Base(arrivedFile), "-", 2)[0]
	if regexp.MustCompile(`(?m)^depends_on:`).MatchString(dep) || !strings.Contains(dep, arrivedKey) {
		t.Fatalf("the dependency should now name the arrival by key %s:\n%s", arrivedKey, dep)
	}
	if out := cs.pin("alice", "deps", "2"); !strings.Contains(out, "arrived numbered") {
		t.Fatalf("pin deps should follow the repointed dependency:\n%s", out)
	}
	if out := cs.pin("alice", "doctor"); !strings.Contains(out, "all clean") {
		t.Fatalf("doctor after the repair:\n%s", out)
	}
	if out := cs.pin("alice", "renumber", "--collisions"); !strings.Contains(out, "No duplicate ids") {
		t.Fatalf("a second repair has nothing to do:\n%s", out)
	}
}

// Review finding 2: a long-lived process (pin browse) remembered the index
// from before another pin added to it, and gave out a number that was taken.
func TestCreateNeverTrustsAnIndexRememberedFromBeforeTheLock(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "keys", "local")
	cs.pin("alice", "todo", "first")
	root := cs.dir("alice")

	wd, _ := os.Getwd()
	os.Chdir(root)
	defer os.Chdir(wd)

	if scopeIndex(root).max != 1 { // this process now remembers: 1 task
		t.Fatalf("setup: %d", scopeIndex(root).max)
	}
	// another pin creates task 2 behind our back
	other := "---\nkey: kbehin\ntitle: made by another pin\nstate: TODO\ncreated_at: 2026-01-01T00:00:00Z\nupdated_at: 2026-01-01T00:00:00Z\n---\n\n# made by another pin\n"
	os.WriteFile(filepath.Join(root, "tasks", "kbehin-made-by-another-pin.md"), []byte(other), 0644)
	f, _ := os.OpenFile(indexPath(root), os.O_APPEND|os.O_WRONLY, 0644)
	f.WriteString("2 kbehin\n")
	f.Close()

	var created int
	err := withProjectWriteLock(root, func() error {
		t2, err := createTaskInCwd([]string{"made in the long-lived process"}, createFlags{})
		if err == nil {
			created = t2.ID
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if created != 3 {
		t.Fatalf("the create must see the other pin's 2 and take 3, got %d", created)
	}
	index := cs.read("alice", ".punchlist/local/index")
	if strings.Count(index, "\n2 ") != 1 || !strings.Contains(index, "2 kbehin") {
		t.Fatalf("number 2 must belong to one task only:\n%s", index)
	}
	// and the record step itself refuses a taken number
	if err := recordLocalNumber(root, 2, "kzzzzz"); err == nil {
		t.Fatal("recordLocalNumber must refuse a number already given to another task")
	}
}

// Review finding 3: numbering an arrival from inside a command that already
// holds the scope's lock waited three seconds on its own lock and then fell
// back to provisional numbers.
func TestNumberingArrivalsUnderAHeldLockDoesNotWaitOnItself(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "keys", "local")
	root := cs.dir("alice")
	arrival := "---\nkey: karriv\ntitle: arrived by pull\nstate: TODO\ncreated_at: 2026-01-01T00:00:00Z\nupdated_at: 2026-01-01T00:00:00Z\n---\n\n# arrived by pull\n"
	// a fresh clone has no tasks/ folder yet: git does not carry empty ones
	if err := os.MkdirAll(filepath.Join(root, "tasks"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "tasks", "karriv-arrived-by-pull.md"), []byte(arrival), 0644); err != nil {
		t.Fatal(err)
	}

	wd, _ := os.Getwd()
	os.Chdir(root)
	defer os.Chdir(wd)
	resetKeyScanCache()

	start := time.Now()
	var created int
	msg := captureStderr(func() {
		err := withProjectWriteLock(root, func() error {
			t2, err := createTaskInCwd([]string{"made under the lock"}, createFlags{})
			if err == nil {
				created = t2.ID
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	})
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("the create waited %s, as if on its own lock", elapsed)
	}
	if strings.Contains(msg, "provisional") || strings.Contains(msg, "busy") {
		t.Fatalf("no provisional numbering should be needed: %q", msg)
	}
	index := cs.read("alice", ".punchlist/local/index")
	if !strings.Contains(index, "1 karriv") || created != 2 {
		t.Fatalf("the arrival is recorded as 1 and the create takes 2; created %d, index:\n%s", created, index)
	}
	if heldRoots[filepath.Clean(root)] != 0 {
		t.Fatal("the lock count must return to zero")
	}
}

// Review finding 4: an index that is deleted (git clean -x does it) is
// rebuilt by age, which can change numbers. That cannot be told from a fresh
// clone, so pin says what it did.
func TestRebuildingAMissingIndexIsAnnounced(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "keys", "local")
	cs.pin("alice", "todo", "one")
	cs.pin("alice", "todo", "two")
	if err := os.Remove(filepath.Join(cs.dir("alice"), ".punchlist", "local", "index")); err != nil {
		t.Fatal(err)
	}
	msg := captureStderr(func() { cs.pin("alice", "ls") })
	if !strings.Contains(msg, "had no local number index") || !strings.Contains(msg, "numbered 2 task(s)") {
		t.Fatalf("a rebuilt index should be announced: %q", msg)
	}
	// a second listing is quiet
	if msg := captureStderr(func() { cs.pin("alice", "ls") }); msg != "" {
		t.Fatalf("nothing to announce the second time: %q", msg)
	}
}

// Review finding 5: a shared number of zero must be written back, and a task
// with no id line must not grow one.
func TestWriteKeepsIDZeroAndNeverInventsAnID(t *testing.T) {
	dir := t.TempDir()
	zero := filepath.Join(dir, "000-zero.md")
	os.WriteFile(zero, []byte("---\nid: 0\ntitle: zero\nstate: TODO\ncreated_at: 2026-01-01T00:00:00Z\nupdated_at: 2026-01-01T00:00:00Z\n---\n\n# zero\n"), 0644)
	keyed := filepath.Join(dir, "kabcde-keyed.md")
	os.WriteFile(keyed, []byte("---\nkey: kabcde\ntitle: keyed\nstate: TODO\ncreated_at: 2026-01-01T00:00:00Z\nupdated_at: 2026-01-01T00:00:00Z\n---\n\n# keyed\n"), 0644)
	for path, wantID := range map[string]bool{zero: true, keyed: false} {
		tk, err := task.Parse(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := tk.Write(path); err != nil {
			t.Fatal(err)
		}
		raw, _ := os.ReadFile(path)
		if has := regexp.MustCompile(`(?m)^id: 0$`).MatchString(string(raw)); has != wantID {
			t.Fatalf("%s: id line present=%v, want %v:\n%s", filepath.Base(path), has, wantID, raw)
		}
		if len(regexp.MustCompile(`(?m)^id:`).FindAllString(string(raw), -1)) > 1 {
			t.Fatalf("%s: id written twice:\n%s", filepath.Base(path), raw)
		}
	}
}

// Review finding 6: a file whose name and frontmatter disagree about the key.
func TestDoctorFlagsKeyMismatch(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "keys", "local")
	cs.pin("alice", "todo", "edited by hand")
	file := filepath.Join(cs.dir("alice"), fileWithSlug(cs, "alice", "edited-by-hand"))
	raw, _ := os.ReadFile(file)
	os.WriteFile(file, regexp.MustCompile(`(?m)^key: \S+$`).ReplaceAll(raw, []byte("key: kzzzzz")), 0644)
	if out, _ := cs.pinTry("alice", "doctor"); !strings.Contains(out, "key_mismatch") {
		t.Fatalf("doctor should flag a file name and frontmatter that disagree on the key:\n%s", out)
	}
}
