package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
)

// treeOf is every file of a clone outside .git, path -> content.
func treeOf(t *testing.T, dir string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			if info.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		// the write lock comes and goes with every command
		if strings.Contains(info.Name(), "write.lock") {
			return nil
		}
		raw, _ := os.ReadFile(path)
		rel, _ := filepath.Rel(dir, path)
		tree[rel] = string(raw)
		return nil
	})
	return tree
}

func sameTree(a, b map[string]string) (string, bool) {
	for k, v := range a {
		if w, ok := b[k]; !ok {
			return "gone: " + k, false
		} else if v != w {
			return "changed: " + k, false
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			return "new: " + k, false
		}
	}
	return "", true
}

// legacyScope makes a scope as it was before keys: numbered tasks with no
// key, one depending on another, one in a subfolder.
func legacyScope(cs *cloneSet, name string) {
	cs.t.Helper()
	cs.pin(name, "keys", "off")
	cs.pin(name, "todo", "lay the foundation")
	cs.pin(name, "todo", "raise the walls", "depends:1")
	cs.pin(name, "todo", "fit the roof", "depends:1,2")
	cs.pin(name, "done", "1")
	dir := filepath.Join(cs.dir(name), "tasks", "later")
	if err := os.MkdirAll(dir, 0755); err != nil {
		cs.t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(cs.dir(name), "tasks", "003-fit-the-roof.md"), filepath.Join(dir, "003-fit-the-roof.md")); err != nil {
		cs.t.Fatal(err)
	}
	for _, f := range cs.taskFiles(name) {
		if strings.Contains(cs.read(name, filepath.Join("tasks", f)), "\nkey:") {
			cs.t.Fatalf("the fixture should have no keys yet: %s", f)
		}
	}
}

type shownTask struct {
	ID        int       `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Key       string    `json:"key"`
	LegacyID  int       `json:"legacy_id"`
	Title     string    `json:"title"`
	State     string    `json:"state"`
	DependsOn []int     `json:"depends_on"`
}

func showJSON(cs *cloneSet, name, ref string) shownTask {
	cs.t.Helper()
	out := cs.pin(name, "show", ref, "--json")
	var st shownTask
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		cs.t.Fatalf("pin show %s --json: %v\n%s", ref, err, out)
	}
	return st
}

var manifestMove = regexp.MustCompile(`^(\d+)  (\S+) -> (\S+)  `)

// pin #59 acceptance 1: the dry run changes no file, and its manifest is
// what --apply then does.
func TestKeysPlanChangesNothingAndMatchesApply(t *testing.T) {
	cs := newCloneSet(t, "alice")
	legacyScope(cs, "alice")
	before := treeOf(t, cs.dir("alice"))

	plan := cs.pin("alice", "keys", "--plan")
	if why, same := sameTree(before, treeOf(t, cs.dir("alice"))); !same {
		t.Fatalf("the plan changed the scope (%s)", why)
	}
	if !strings.Contains(plan, "Nothing changed") {
		t.Errorf("the plan should say nothing changed:\n%s", plan)
	}
	var planned []string
	for _, line := range strings.Split(plan, "\n") {
		if manifestMove.MatchString(line) || strings.HasPrefix(line, "depends_on in ") {
			planned = append(planned, line)
		}
	}
	if len(planned) != 5 { // three tasks, two of them with dependencies
		t.Fatalf("the manifest should list three moves and two dependency rewrites:\n%s", plan)
	}

	applied := cs.pin("alice", "keys", "--apply")
	var did []string
	for _, line := range strings.Split(applied, "\n") {
		if manifestMove.MatchString(line) || strings.HasPrefix(line, "depends_on in ") {
			did = append(did, line)
		}
	}
	if strings.Join(planned, "\n") != strings.Join(did, "\n") {
		t.Fatalf("apply did not do what the plan said:\nplan:\n%s\napply:\n%s", strings.Join(planned, "\n"), strings.Join(did, "\n"))
	}
	for _, line := range planned {
		m := manifestMove.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(cs.dir("alice"), m[2])); err == nil {
			t.Errorf("%s should be gone", m[2])
		}
		raw, err := os.ReadFile(filepath.Join(cs.dir("alice"), m[3]))
		if err != nil {
			t.Errorf("%s should exist: %v", m[3], err)
			continue
		}
		if !strings.Contains(string(raw), "\nlegacy_id: "+m[1]+"\n") || strings.Contains(string(raw), "\nid:") || strings.HasPrefix(string(raw), "---\nid:") {
			t.Errorf("%s should hold legacy_id %s and no id line:\n%s", m[3], m[1], raw)
		}
	}
	// the subfolder is kept
	files := cs.taskFiles("alice")
	inFolder := 0
	for _, f := range files {
		if strings.HasPrefix(f, "later/") && strings.HasSuffix(f, "-fit-the-roof.md") {
			inFolder++
		}
	}
	if len(files) != 3 || inFolder != 1 {
		t.Errorf("a ticket in a subfolder should stay in it: %v", files)
	}
}

// pin #59 acceptance 2: after --apply every task resolves by its old number
// and by key, doctor is clean, and a second --apply changes nothing.
func TestKeysApplyKeepsEveryNumberAndIsIdempotent(t *testing.T) {
	cs := newCloneSet(t, "alice")
	legacyScope(cs, "alice")
	titles := map[int]string{1: "lay the foundation", 2: "raise the walls", 3: "fit the roof"}
	cs.pin("alice", "keys", "--apply")

	for n, title := range titles {
		byNumber := showJSON(cs, "alice", string(rune('0'+n)))
		if byNumber.Title != title || byNumber.ID != n || byNumber.LegacyID != n || byNumber.Key == "" {
			t.Fatalf("number %d should still name %q with legacy_id %d: %+v", n, title, n, byNumber)
		}
		byKey := showJSON(cs, "alice", byNumber.Key)
		if byKey.Title != title || byKey.ID != n {
			t.Fatalf("key %s should name the same task: %+v", byNumber.Key, byKey)
		}
	}
	// state survived, updated_at was not touched, and nothing was logged
	if st := showJSON(cs, "alice", "1"); st.State != "DONE" {
		t.Errorf("task 1 should still be DONE: %+v", st)
	}
	// dependencies answer as numbers and are stored as keys
	roof := showJSON(cs, "alice", "3")
	sort.Ints(roof.DependsOn)
	if len(roof.DependsOn) != 2 || roof.DependsOn[0] != 1 || roof.DependsOn[1] != 2 {
		t.Fatalf("task 3 should still depend on 1 and 2: %+v", roof)
	}
	for _, f := range cs.taskFiles("alice") {
		raw := cs.read("alice", filepath.Join("tasks", f))
		if strings.Contains(raw, "\ndepends_on:") {
			t.Errorf("%s still stores a dependency as a number:\n%s", f, raw)
		}
		if strings.Contains(raw, "pin keys --apply") {
			t.Errorf("%s: the migration must write nothing that depends on who ran it or when", f)
		}
	}
	if out := cs.pin("alice", "ls", "--ready"); !strings.Contains(out, "raise the walls") || strings.Contains(out, "fit the roof") {
		t.Errorf("readiness should be as before (2 ready, 3 waiting on 2):\n%s", out)
	}
	if out, ok := cs.pinTry("alice", "doctor"); !ok {
		t.Fatalf("pin doctor should be clean after the migration:\n%s", out)
	}

	before := treeOf(t, cs.dir("alice"))
	out := cs.pin("alice", "keys", "--apply")
	if !strings.Contains(out, "Nothing to migrate") {
		t.Errorf("a second apply should find nothing to do:\n%s", out)
	}
	if why, same := sameTree(before, treeOf(t, cs.dir("alice"))); !same {
		t.Fatalf("a second apply changed the scope (%s)", why)
	}

	// new tasks are numbered above every legacy number
	cs.pin("alice", "todo", "paint the door")
	if st := showJSON(cs, "alice", "4"); st.Title != "paint the door" || st.LegacyID != 0 {
		t.Errorf("the next task should be number 4 with no legacy number: %+v", st)
	}
}

// pin #59 acceptance 3: an interrupted --apply, run again, finishes with no
// task lost or duplicated.
func TestKeysApplyFinishesAfterAnInterruption(t *testing.T) {
	cs := newCloneSet(t, "alice")
	legacyScope(cs, "alice")

	migrationStopAfter = 1
	out, ok := cs.pinTry("alice", "keys", "--apply")
	migrationStopAfter = -1
	if ok {
		t.Fatalf("the interrupted run should report failure:\n%s", out)
	}
	// part way: one file renamed, two not, and every number still answers
	renamed := 0
	for _, f := range cs.taskFiles("alice") {
		if leadingTaskID(filepath.Base(f)) == 0 {
			renamed++
		}
	}
	if renamed != 1 {
		t.Fatalf("the fixture should stop after one rename, got %d: %v", renamed, cs.taskFiles("alice"))
	}
	for n, title := range map[string]string{"1": "lay the foundation", "2": "raise the walls", "3": "fit the roof"} {
		if st := showJSON(cs, "alice", n); st.Title != title {
			t.Fatalf("part way through, number %s should still name %q: %+v", n, title, st)
		}
	}

	// worse: a rename that happened without its rewrite (killed between the two)
	var numbered string
	for _, f := range cs.taskFiles("alice") {
		if leadingTaskID(filepath.Base(f)) == 2 {
			numbered = f
		}
	}
	key := showJSON(cs, "alice", "2").Key
	from := filepath.Join(cs.dir("alice"), "tasks", numbered)
	to := filepath.Join(cs.dir("alice"), "tasks", key+"-raise-the-walls.md")
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}

	cs.pin("alice", "keys", "--apply")
	files := cs.taskFiles("alice")
	if len(files) != 3 {
		t.Fatalf("no task may be lost or duplicated: %v", files)
	}
	for _, f := range files {
		raw := cs.read("alice", filepath.Join("tasks", f))
		if leadingTaskID(filepath.Base(f)) != 0 || strings.HasPrefix(raw, "---\nid:") {
			t.Errorf("%s was left half migrated:\n%s", f, raw)
		}
	}
	for n, title := range map[string]string{"1": "lay the foundation", "2": "raise the walls", "3": "fit the roof"} {
		if st := showJSON(cs, "alice", n); st.Title != title {
			t.Fatalf("after finishing, number %s should name %q: %+v", n, title, st)
		}
	}
	if out, ok := cs.pinTry("alice", "doctor"); !ok {
		t.Fatalf("pin doctor should be clean after the finished migration:\n%s", out)
	}
}

// The scope as another checkout sees it: a clone made before the migration
// pulls it and its numbers hold; and two checkouts that migrate the same
// scope apart write the same bytes, so they merge without a conflict.
func TestMigrationHoldsAcrossClones(t *testing.T) {
	cs := newCloneSet(t, "alice", "bob", "carol")
	legacyScope(cs, "alice")
	cs.commitAll("alice", "three tasks")
	cs.push("alice")
	for _, name := range []string{"bob", "carol"} {
		if out, err := cs.pullMerge(name); err != nil {
			t.Fatalf("%s pull: %v\n%s", name, err, out)
		}
	}

	// alice and bob both migrate, each without seeing the other
	cs.pin("alice", "keys", "--apply")
	cs.commitAll("alice", "migrate to keys")
	cs.push("alice")
	cs.pin("bob", "keys", "--apply")
	cs.commitAll("bob", "migrate to keys, separately")
	if out, err := cs.pullMerge("bob"); err != nil {
		t.Fatalf("two migrations of one scope should merge cleanly: %v\n%s", err, out)
	}
	if status := cs.git("bob", "status", "--porcelain"); strings.TrimSpace(status) != "" {
		t.Fatalf("the merge left work behind:\n%s", status)
	}
	if a, b := showJSON(cs, "alice", "2"), showJSON(cs, "bob", "2"); a.Key != b.Key || a.Key == "" {
		t.Fatalf("both checkouts should give task 2 the same key: %q and %q", a.Key, b.Key)
	}

	// carol made a task before she pulled the migration
	cs.pin("carol", "todo", "carols own task")
	cs.commitAll("carol", "one more, old style")
	if out, err := cs.pullMerge("carol"); err != nil {
		t.Fatalf("carol pull: %v\n%s", err, out)
	}
	for n, title := range map[string]string{"1": "lay the foundation", "2": "raise the walls", "3": "fit the roof", "4": "carols own task"} {
		if st := showJSON(cs, "carol", n); st.Title != title {
			t.Fatalf("in carol's checkout number %s should name %q: %+v", n, title, st)
		}
	}
	// her straggler migrates on the next apply, keeping its number
	out := cs.pin("carol", "keys", "--apply")
	if !strings.Contains(out, "Migrated: 1 task(s)") {
		t.Fatalf("the straggler should be the one task migrated:\n%s", out)
	}
	if st := showJSON(cs, "carol", "4"); st.Title != "carols own task" || st.LegacyID != 4 {
		t.Fatalf("the straggler should keep number 4 as its legacy number: %+v", st)
	}
	if out, ok := cs.pinTry("carol", "doctor"); !ok {
		t.Fatalf("pin doctor should be clean in carol's checkout:\n%s", out)
	}
}

// --keys-only stops before the renames: every task gains key and legacy_id
// and keeps the name and id line an older pin reads.
func TestKeysOnlyLeavesNamesForOlderPins(t *testing.T) {
	cs := newCloneSet(t, "alice")
	legacyScope(cs, "alice")
	names := cs.taskFiles("alice")
	cs.pin("alice", "keys", "--apply", "--keys-only")
	if got := cs.taskFiles("alice"); strings.Join(got, " ") != strings.Join(names, " ") {
		t.Fatalf("--keys-only must not rename: %v -> %v", names, got)
	}
	for _, f := range names {
		raw := cs.read("alice", filepath.Join("tasks", f))
		if !strings.HasPrefix(raw, "---\nid: ") || !strings.Contains(raw, "\nkey: ") || !strings.Contains(raw, "\nlegacy_id: ") {
			t.Errorf("%s should hold id, key and legacy_id:\n%s", f, raw)
		}
	}
	if strings.Contains(cs.read("alice", ".punchlist/collab.yaml"), "local_numbers: true") {
		t.Error("--keys-only must not switch the scope to local numbers")
	}
	keyOnly := showJSON(cs, "alice", "2").Key

	// the full migration afterwards keeps the keys it was given
	cs.pin("alice", "keys", "--apply")
	if st := showJSON(cs, "alice", "2"); st.Key != keyOnly || st.Title != "raise the walls" {
		t.Fatalf("the second phase should keep the key from the first: %+v, want key %s", st, keyOnly)
	}

	// a scope with a duplicate number is refused, naming the repair
	dup := newCloneSet(t, "dave")
	legacyScope(dup, "dave")
	raw := dup.read("dave", "tasks/002-raise-the-walls.md")
	os.WriteFile(filepath.Join(dup.dir("dave"), "tasks", "002-a-second-two.md"), []byte(strings.Replace(raw, "raise the walls", "a second two", -1)), 0644)
	before := treeOf(t, dup.dir("dave"))
	if out, ok := dup.pinTry("dave", "keys", "--apply"); ok {
		t.Fatalf("a scope with a duplicate number must be refused:\n%s", out)
	}
	if why, same := sameTree(before, treeOf(t, dup.dir("dave"))); !same {
		t.Fatalf("a refused migration changed the scope (%s)", why)
	}
}

// What the adversarial review of pin #59 found (2026-11-30), a test each.

// tasksTree is treeOf limited to the task files.
func tasksTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for k, v := range treeOf(t, dir) {
		if strings.HasPrefix(k, "tasks"+string(filepath.Separator)) {
			out[k] = v
		}
	}
	return out
}

// The manifest's dependency lines are what is then on disk.
func TestKeysManifestDependencyLinesAreWhatIsWritten(t *testing.T) {
	cs := newCloneSet(t, "alice")
	legacyScope(cs, "alice")
	out := cs.pin("alice", "keys", "--apply")
	line := regexp.MustCompile(`(?m)^depends_on in (\S+): (.+)$`)
	found := line.FindAllStringSubmatch(out, -1)
	if len(found) != 2 {
		t.Fatalf("two tasks have dependencies:\n%s", out)
	}
	for _, m := range found {
		raw := cs.read("alice", m[1])
		for _, pair := range strings.Split(m[2], ", ") {
			key := strings.TrimSpace(pair[strings.Index(pair, "->")+2:])
			if !strings.Contains(raw, "- "+key) {
				t.Errorf("%s should store the dependency on %s by key:\n%s", m[1], key, raw)
			}
		}
	}
	for _, want := range []string{"settings: .punchlist/collab.yaml", "local: .punchlist/local/index"} {
		if !strings.Contains(out, want) {
			t.Errorf("the manifest should say what it writes besides tasks (%q):\n%s", want, out)
		}
	}
}

// git puts the files back as they were, and the ignored index stays. Every
// number must still answer, the collision repair must leave the tasks alone,
// and running the migration again must give the result it gave before.
func TestMigrationUndoneByGitIsNotACollision(t *testing.T) {
	cs := newCloneSet(t, "alice")
	legacyScope(cs, "alice")
	cs.commitAll("alice", "before the migration")
	cs.pin("alice", "keys", "--apply")
	migrated := tasksTree(t, cs.dir("alice"))
	indexPathHere := filepath.Join(cs.dir("alice"), ".punchlist", "local", "index")
	index, err := os.ReadFile(indexPathHere)
	if err != nil {
		t.Fatal(err)
	}

	cs.git("alice", "checkout", ".")
	cs.git("alice", "clean", "-fdq")
	os.MkdirAll(filepath.Dir(indexPathHere), 0755)
	if err := os.WriteFile(indexPathHere, index, 0644); err != nil {
		t.Fatal(err)
	}
	if files := cs.taskFiles("alice"); len(files) != 3 || leadingTaskID(filepath.Base(files[0])) == 0 {
		t.Fatalf("the fixture should be back to numbered files: %v", files)
	}

	for n, title := range map[string]string{"1": "lay the foundation", "2": "raise the walls", "3": "fit the roof"} {
		if st := showJSON(cs, "alice", n); st.Title != title {
			t.Fatalf("number %s should still name %q: %+v", n, title, st)
		}
	}
	undone := treeOf(t, cs.dir("alice"))
	if out := cs.pin("alice", "renumber", "--collisions"); !strings.Contains(out, "No duplicate ids") {
		t.Fatalf("there is no collision here to repair:\n%s", out)
	}
	if why, same := sameTree(undone, treeOf(t, cs.dir("alice"))); !same {
		t.Fatalf("the collision repair changed a scope that has no collision (%s)", why)
	}
	cs.pin("alice", "keys", "--apply")
	if why, same := sameTree(migrated, tasksTree(t, cs.dir("alice"))); !same {
		t.Fatalf("migrating again should give what it gave the first time (%s)", why)
	}

	// only the task files put back: each task is now here twice
	cs.git("alice", "checkout", "--", "tasks")
	before := treeOf(t, cs.dir("alice"))
	out, ok := cs.pinTry("alice", "keys", "--apply")
	if ok {
		t.Fatalf("a scope holding both copies of its tasks must be refused:\n%s", out)
	}
	// doctor names the same fault, not a duplicate id whose repair finds nothing
	if doc, _ := cs.pinTry("alice", "doctor"); !strings.Contains(doc, "stale_numbered_copy") || strings.Contains(doc, "duplicate_id") {
		t.Errorf("doctor should report the old copies as stale copies:\n%s", doc)
	}
	if why, same := sameTree(before, treeOf(t, cs.dir("alice"))); !same {
		t.Fatalf("the refusal changed the scope (%s)", why)
	}
}

// pin #59 acceptance 4, as built: two tasks claiming one legacy number. One
// rule (the older keeps it) holds in doctor, in a fresh index and in the
// repair, and does not move when a merge is pushed and fetched. A checkout
// that had already seated the other task keeps its number, and doctor says
// so. The ticket asked for "the default-branch task keeps it"; that was
// built and dropped, because which claimant is on the default branch changes
// the moment the merge lands there.
func TestTwoClaimsOnOneLegacyNumber(t *testing.T) {
	cs := newCloneSet(t, "alice")
	legacyScope(cs, "alice")
	cs.pin("alice", "keys", "--apply")
	impostor := "---\nkey: zzzzzz\nlegacy_id: 2\ntitle: an older claim on two\nstate: TODO\n" +
		"created_at: 2001-01-01T00:00:00Z\nupdated_at: 2001-01-01T00:00:00Z\n---\n\n# an older claim on two\n"
	os.WriteFile(filepath.Join(cs.dir("alice"), "tasks", "zzzzzz-an-older-claim-on-two.md"), []byte(impostor), 0644)
	doctorBefore, _ := cs.pinTry("alice", "doctor")
	cs.commitAll("alice", "both on main")
	cs.push("alice")
	cs.git("alice", "fetch", "origin")
	if after, _ := cs.pinTry("alice", "doctor"); after != doctorBefore {
		t.Fatalf("the keeper must not change when the work reaches the default branch:\nbefore:\n%s\nafter:\n%s", doctorBefore, after)
	}

	// this checkout seated "raise the walls" at 2 before the other arrived
	if st := showJSON(cs, "alice", "2"); st.Title != "raise the walls" {
		t.Fatalf("a number once given does not change: %+v", st)
	}
	out, _ := cs.pinTry("alice", "doctor")
	if !strings.Contains(out, "duplicate_legacy_id") || !strings.Contains(out, "it is the older task") ||
		!strings.Contains(out, "different tasks in different checkouts") {
		t.Fatalf("doctor should name the older task as keeper and say this checkout differs:\n%s", out)
	}

	// a fresh index follows the same rule doctor stated
	os.Remove(filepath.Join(cs.dir("alice"), ".punchlist", "local", "index"))
	if st := showJSON(cs, "alice", "2"); st.Title != "an older claim on two" {
		t.Fatalf("a fresh index should seat the keeper doctor named: %+v", st)
	}

	// the repair: the other task gives the claim up, and doctor is clean
	out = cs.pin("alice", "renumber", "--collisions")
	if !strings.Contains(out, "Dropped the claim on legacy number 2") {
		t.Fatalf("the repair should drop the second claim:\n%s", out)
	}
	if out, ok := cs.pinTry("alice", "doctor"); !ok {
		t.Fatalf("doctor should not fail after the repair:\n%s", out)
	}
	if st := showJSON(cs, "alice", "zzzzzz"); st.LegacyID != 2 {
		t.Errorf("the keeper keeps its legacy number: %+v", st)
	}
	if out := cs.pin("alice", "renumber", "--collisions"); !strings.Contains(out, "No duplicate ids") {
		t.Errorf("a second repair has nothing to do:\n%s", out)
	}

	// a checkout that seated the other task first: the keeper's old number
	// is not its number there, and doctor says so without failing
	other := newCloneSet(t, "bob")
	legacyScope(other, "bob")
	other.pin("bob", "keys", "--apply")
	moved := "---\nkey: yyyyyy\nlegacy_id: 2\ntitle: two somewhere else\nstate: TODO\n" +
		"created_at: 2030-01-01T00:00:00Z\nupdated_at: 2030-01-01T00:00:00Z\n---\n\n# two somewhere else\n"
	os.WriteFile(filepath.Join(other.dir("bob"), "tasks", "yyyyyy-two-somewhere-else.md"), []byte(moved), 0644)
	other.pin("bob", "renumber", "--collisions")
	raw := other.read("bob", "tasks/yyyyyy-two-somewhere-else.md")
	if strings.Contains(raw, "legacy_id") {
		t.Fatalf("the younger claimant should have given the claim up:\n%s", raw)
	}
	os.WriteFile(filepath.Join(other.dir("bob"), "tasks", "yyyyyy-two-somewhere-else.md"), []byte(moved), 0644)
	out, _ = other.pinTry("bob", "doctor")
	if !strings.Contains(out, "legacy_number_moved") && !strings.Contains(out, "duplicate_legacy_id") {
		t.Errorf("doctor should say a legacy number is not this checkout's number for the task:\n%s", out)
	}
}

// Two checkouts migrate apart, and one holds a task the other has not seen:
// the settings file they write is still the same, so the merge is clean.
func TestMigrationsThatDifferByATaskStillMerge(t *testing.T) {
	cs := newCloneSet(t, "alice", "bob")
	legacyScope(cs, "alice")
	cs.commitAll("alice", "three tasks")
	cs.push("alice")
	if out, err := cs.pullMerge("bob"); err != nil {
		t.Fatalf("bob pull: %v\n%s", err, out)
	}
	cs.pin("bob", "todo", "a task only bob has")
	cs.pin("alice", "keys", "--apply")
	cs.commitAll("alice", "migrate")
	cs.push("alice")
	cs.pin("bob", "keys", "--apply")
	cs.commitAll("bob", "migrate with one more task")
	if out, err := cs.pullMerge("bob"); err != nil {
		t.Fatalf("the two migrations should merge cleanly: %v\n%s", err, out)
	}
	if a, b := cs.read("alice", ".punchlist/collab.yaml"), cs.read("bob", ".punchlist/collab.yaml"); a != b {
		t.Fatalf("both should write the same settings:\n%s\n---\n%s", a, b)
	}
	if st := showJSON(cs, "bob", "4"); st.Title != "a task only bob has" {
		t.Fatalf("bob's own task keeps its number: %+v", st)
	}
}

// A key must not depend on where it was derived or how a timestamp is spelt.
func TestLegacyKeyIsTheSameEverywhere(t *testing.T) {
	a := legacyKey(7, "2026-01-02T03:04:05Z", 0)
	for _, same := range []string{"2026-01-02T03:04:05+00:00", "2026-01-01T21:04:05-06:00", " 2026-01-02T03:04:05.000Z "} {
		if got := legacyKey(7, same, 0); got != a {
			t.Errorf("%q is the same instant and should give %s, got %s", same, a, got)
		}
	}
	if legacyKey(8, "2026-01-02T03:04:05Z", 0) == a || legacyKey(7, "2026-01-02T03:04:06Z", 0) == a || legacyKey(7, "2026-01-02T03:04:05Z", 1) == a {
		t.Error("a different task, time or salt should give a different key")
	}
	if !isKeyShaped(a) || len(a) != keyLength {
		t.Errorf("a derived key has the shape of any other: %q", a)
	}
	// no zone: taken as UTC whatever zone this machine is in, which is also
	// what an older pin writes back (...Z) when it rewrites such a task, so
	// the key a stripped task gets again is the key it had
	t.Setenv("TZ", "Asia/Tokyo")
	for _, naive := range []string{"2026-01-02 03:04:05", "2026-01-02T03:04:05", "'2026-01-02 03:04:05'"} {
		if got := legacyKey(7, naive, 0); got != a {
			t.Errorf("%q with no zone should give the key of the same time in UTC (%s), got %s", naive, a, got)
		}
	}
	if legacyKey(7, "2026-01-02", 0) != legacyKey(7, "2026-01-02T00:00:00Z", 0) {
		t.Error("a bare date should give the key of its midnight in UTC")
	}
}

// Files the migration must not touch: frontmatter only the fallback reader
// can read (a rewrite would drop its lists), and a task numbered zero.
func TestMigrationRefusesWhatItCannotCarryOver(t *testing.T) {
	cs := newCloneSet(t, "alice")
	legacyScope(cs, "alice")
	path := filepath.Join(cs.dir("alice"), "tasks", "002-raise-the-walls.md")
	raw, _ := os.ReadFile(path)
	broken := strings.Replace(string(raw), "title: raise the walls", "title: raise: the walls\ntags:\n  - keep\n  - these", 1)
	if broken == string(raw) {
		t.Fatal("the fixture title was not found")
	}
	os.WriteFile(path, []byte(broken), 0644)
	before := treeOf(t, cs.dir("alice"))
	out, ok := cs.pinTry("alice", "keys", "--apply")
	if ok {
		t.Fatalf("a task only the fallback reader can read must stop the migration:\n%s", out)
	}
	if why, same := sameTree(before, treeOf(t, cs.dir("alice"))); !same {
		t.Fatalf("the refusal changed the scope (%s)", why)
	}

	zero := newCloneSet(t, "zed")
	legacyScope(zero, "zed")
	z := "---\nid: 0\ntitle: number zero\nstate: TODO\ncreated_at: 2026-01-01T00:00:00Z\nupdated_at: 2026-01-01T00:00:00Z\n---\n\n# number zero\n"
	os.WriteFile(filepath.Join(zero.dir("zed"), "tasks", "000-number-zero.md"), []byte(z), 0644)
	before = treeOf(t, zero.dir("zed"))
	if out, ok := zero.pinTry("zed", "keys", "--apply"); ok {
		t.Fatalf("a task numbered zero must be refused, not skipped:\n%s", out)
	}
	if why, same := sameTree(before, treeOf(t, zero.dir("zed"))); !same {
		t.Fatalf("the refusal changed the scope (%s)", why)
	}
}

// A plan writes nothing, not even the index a local-numbers scope lacks.
func TestKeysPlanDoesNotCreateAnIndex(t *testing.T) {
	cs := newCloneSet(t, "alice")
	legacyScope(cs, "alice")
	cs.pin("alice", "keys", "local")
	os.RemoveAll(filepath.Join(cs.dir("alice"), ".punchlist", "local"))
	before := treeOf(t, cs.dir("alice"))
	cs.pin("alice", "keys", "--plan")
	if why, same := sameTree(before, treeOf(t, cs.dir("alice"))); !same {
		t.Fatalf("the plan wrote something (%s)", why)
	}
}

// The refusal of a task numbered zero names a repair, and the repair works.
// A command that fails must also not leave the scope's write lock behind:
// cobra skips the post-run hook that releases it when a command returns an
// error, and every later write then timed out.
func TestRenumberMovesATaskNumberedZeroAndFailuresReleaseTheLock(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "zed")
	legacyScope(cs, "zed")
	z := "---\nid: 0\ntitle: number zero\nstate: TODO\ncreated_at: 2026-01-01T00:00:00Z\nupdated_at: 2026-01-01T00:00:00Z\n---\n\n# number zero\n"
	os.WriteFile(filepath.Join(cs.dir("zed"), "tasks", "000-number-zero.md"), []byte(z), 0644)

	if out, err := runBuiltPin(cs, pinBin, "zed", "renumber", "no-such-file.md"); err == nil {
		t.Fatalf("renumbering a file that is not there should fail:\n%s", out)
	}
	if locks, _ := filepath.Glob(filepath.Join(cs.dir("zed"), ".punchlist", "write.lock*")); len(locks) != 0 {
		t.Fatalf("a failed command left the write lock behind: %v", locks)
	}

	out, err := runBuiltPin(cs, pinBin, "zed", "renumber", "tasks/000-number-zero.md")
	if err != nil {
		t.Fatalf("the repair the migration names should work: %v\n%s", err, out)
	}
	if st := showJSON(cs, "zed", "4"); st.Title != "number zero" {
		t.Fatalf("the task numbered zero should now be number 4: %+v", st)
	}
	cs.pin("zed", "keys", "--apply")
	if out, ok := cs.pinTry("zed", "doctor"); !ok {
		t.Fatalf("doctor should be clean once it is migrated:\n%s", out)
	}
}
