package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"punchlist/task"
)

// keyOf reads the key pin wrote into the task with the given id.
func keyOf(t *testing.T, id int) string {
	t.Helper()
	path, err := findTaskFile(id)
	if err != nil {
		t.Fatal(err)
	}
	tsk, err := task.Parse(path)
	if err != nil {
		t.Fatal(err)
	}
	return tsk.Key
}

// writeKeyed drops a task with a chosen key straight onto disk.
func writeKeyed(t *testing.T, id int, key, title string) {
	t.Helper()
	tasksPath, err := tasksDir()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tsk := &task.Task{ID: id, Key: key, Title: title, State: task.StateTodo, CreatedAt: now, UpdatedAt: now}
	if err := tsk.Write(filepath.Join(tasksPath, paddedFilename(id, title))); err != nil {
		t.Fatal(err)
	}
}

func TestNewKeyShape(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 2000; i++ {
		k, err := newKey()
		if err != nil {
			t.Fatal(err)
		}
		if len(k) != keyLength || !isKeyShaped(k) {
			t.Fatalf("bad key %q", k)
		}
		if k[0] < 'a' || k[0] > 'z' {
			t.Fatalf("key %q must start with a letter so no prefix reads as a number", k)
		}
		seen[k] = true
	}
	if len(seen) < 1990 {
		t.Fatalf("keys are not random enough: %d distinct of 2000", len(seen))
	}
}

func TestCreateMintsKeyAndPrintsIt(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")

	out, err := executeCommand("todo", "first keyed task")
	if err != nil {
		t.Fatal(err)
	}
	key := keyOf(t, 1)
	if len(key) != keyLength {
		t.Fatalf("task 1 should be born with a key, got %q", key)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if last := lines[len(lines)-1]; !strings.HasPrefix(last, "Created task 1: ") {
		t.Fatalf("the Created line must keep its shape and stay last, for the MCP and scripts; got %q", last)
	}
	if !strings.Contains(out, "Key: "+key) {
		t.Fatalf("create should print the key, got:\n%s", out)
	}
}

func TestKeysOffByDefaultInExistingScope(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")

	// an existing scope has no collab settings
	root, _ := punchlistRoot()
	if err := os.Remove(collabPath(root)); err != nil {
		t.Fatal(err)
	}
	out, _ := executeCommand("todo", "plain task")
	if key := keyOf(t, 1); key != "" {
		t.Fatalf("a scope without keys: true must not mint, got %q", key)
	}
	if strings.Contains(out, "Key:") {
		t.Fatalf("no key line expected:\n%s", out)
	}
	raw, _ := os.ReadFile(doctorFindTask(t, "plain-task"))
	if strings.Contains(string(raw), "key:") {
		t.Fatalf("file must be unchanged in shape:\n%s", raw)
	}
}

func TestResolveByNumberKeyAndPrefix(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	writeKeyed(t, 1, "kaaaaa", "one")
	writeKeyed(t, 2, "kaabbb", "two")
	writeKeyed(t, 3, "mzzzzz", "three")

	for token, want := range map[string]int{
		"2": 2, "kaaaaa": 1, "KAAAAA": 1, "kaab": 2, "mzzz": 3, "mzzzzz": 3,
	} {
		got, err := resolveTaskRef(token)
		if err != nil || got != want {
			t.Errorf("resolveTaskRef(%q) = %d, %v; want %d", token, got, err, want)
		}
	}

	// under the minimum prefix, unknown, and not key-shaped: all plain errors
	for _, token := range []string{"kaa", "qqqq", "fix-it", "k1aa"} {
		if _, err := resolveTaskRef(token); err == nil || errors.Is(err, errAmbiguousKey) {
			t.Errorf("resolveTaskRef(%q) should be a plain invalid-id error, got %v", token, err)
		}
	}
}

func TestAmbiguousPrefixChangesNothing(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	writeKeyed(t, 1, "kaaaab", "one")
	writeKeyed(t, 2, "kaaaac", "two")

	if _, err := resolveTaskRef("kaaaa"); !errors.Is(err, errAmbiguousKey) {
		t.Fatalf("want ambiguous error, got %v", err)
	}

	before := snapshotTasks(t)
	for _, args := range [][]string{
		{"done", "kaaaa"},
		{"note", "kaaaa", "should not land"},
		{"todo", "kaaaa"}, // must not become a task titled kaaaa
		{"show", "kaaaa"},
	} {
		exitCode = 0
		_, err := executeCommand(args...)
		if err == nil && exitCode == 0 {
			t.Errorf("pin %v should fail on an ambiguous prefix", args)
		}
	}
	exitCode = 0
	if after := snapshotTasks(t); after != before {
		t.Fatalf("an ambiguous prefix changed the store:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// snapshotTasks renders every task file's name and content as one string.
func snapshotTasks(t *testing.T) string {
	t.Helper()
	tasksPath, err := tasksDir()
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(tasksPath)
	var b strings.Builder
	for _, e := range entries {
		raw, _ := os.ReadFile(filepath.Join(tasksPath, e.Name()))
		b.WriteString("== " + e.Name() + "\n" + string(raw))
	}
	return b.String()
}

func TestCommandsAcceptKey(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	executeCommand("todo", "keyed target")
	key := keyOf(t, 1)

	steps := [][]string{
		{"begun", key},
		{"note", key, "note by key"},
		{"pri", key[:4], "2"}, // a prefix works where only a reference can appear
		{"tag", key, "alpha"},
		{"acceptance", "add", key, "works by key"},
		{"check", key, "1"},
		{"section", "set", key, "Problem", "stated by key"},
		{"done", key}, // state and tag commands also take words, so they need the full key
	}
	for _, args := range steps {
		exitCode = 0
		if _, err := executeCommand(args...); err != nil || exitCode != 0 {
			t.Fatalf("pin %v failed (err %v, exit %d)", args, err, exitCode)
		}
	}
	path, _ := findTaskFile(1)
	tsk, _ := task.Parse(path)
	if tsk.State != task.StateDone || tsk.Priority != 2 || len(tsk.Tags) != 1 || tsk.Key != key {
		t.Fatalf("mutations by key did not all land: %+v", tsk)
	}
	for _, want := range []string{"note by key", "- [x] works by key", "stated by key"} {
		if !strings.Contains(tsk.Body, want) {
			t.Errorf("body missing %q", want)
		}
	}
	out, _ := executeCommand("show", key)
	if !strings.Contains(out, "Key: "+key) || !strings.Contains(out, "ID: 1") {
		t.Fatalf("show by key:\n%s", out)
	}
}

// The state commands create a task from bare words and pin tag takes tag
// words after ids, so in both a key prefix could be an ordinary word. They
// refuse a prefix that matches a task and never act on it.
func TestStateAndTagCommandsNeedFullKey(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	writeKeyed(t, 1, "cakeaa", "one")
	writeKeyed(t, 2, "mzzzzz", "two")

	before := snapshotTasks(t)
	for _, args := range [][]string{
		{"done", "cake"},          // would otherwise close task 1, or mint a task titled cake
		{"todo", "cake"},          //
		{"tag", "2", "cake", "x"}, // would otherwise tag task 1 as well
	} {
		exitCode = 0
		_, err := executeCommand(args...)
		if args[0] == "tag" {
			continue // judged by the snapshot below: only task 2 may change
		}
		if err == nil && exitCode == 0 {
			t.Errorf("pin %v should refuse a key prefix", args)
		}
	}
	exitCode = 0
	after := snapshotTasks(t)
	if strings.Count(after, "== ") != 2 {
		t.Fatalf("a task was minted from a key prefix:\n%s", after)
	}
	one := func(s string) string { return s[strings.Index(s, "== 001"):strings.Index(s, "== 002")] }
	if one(before) != one(after) {
		t.Fatalf("task 1 was changed through a key prefix:\n%s", one(after))
	}

	// a title that merely starts with a key prefix is still a title
	exitCode = 0
	if _, err := executeCommand("todo", "cake for the launch"); err != nil || exitCode != 0 {
		t.Fatalf("a title starting with a key prefix should create a task")
	}
	if got := strings.Count(snapshotTasks(t), "== "); got != 3 {
		t.Fatalf("want 3 tasks after the titled create, got %d", got)
	}
}

func TestKeySurvivesEveryMutation(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	executeCommand("todo", "stable identity")
	key := keyOf(t, 1)
	for _, args := range [][]string{
		{"begun", "1"}, {"note", "1", "n"}, {"pri", "1", "3"}, {"tag", "1", "x"},
		{"due", "1", "2030-01-01"}, {"meta", "1", "k=v"}, {"done", "1"}, {"todo", "1"},
		{"section", "set", "1", "Problem", "p"}, {"acceptance", "add", "1", "a"}, {"check", "1", "1"},
		{"doctor", "--fix"},
	} {
		executeCommand(args...)
		if got := keyOf(t, 1); got != key {
			t.Fatalf("key changed from %s to %q after pin %v", key, got, args)
		}
	}
}

// A field a newer pin adds must survive a rewrite by this one. 1.3.10 dropped
// unknown fields, which is why key minting had to be gated per scope.
func TestUnknownFrontmatterFieldsSurviveRewrite(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	executeCommand("todo", "carries a future field")
	path, _ := findTaskFile(1)
	raw, _ := os.ReadFile(path)
	withFuture := strings.Replace(string(raw), "title:", "from_the_future: kept\nfuture_list:\n  - a\n  - b\ntitle:", 1)
	if err := os.WriteFile(path, []byte(withFuture), 0644); err != nil {
		t.Fatal(err)
	}
	executeCommand("note", "1", "a rewrite")
	executeCommand("done", "1")
	after, _ := os.ReadFile(path)
	for _, want := range []string{"from_the_future: kept", "future_list:", "- a", "- b"} {
		if !strings.Contains(string(after), want) {
			t.Fatalf("unknown field %q was dropped on rewrite:\n%s", want, after)
		}
	}
}

func TestLogLinesCarryActor(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	t.Setenv("PIN_ACTOR", "agent:claude@mjolnir")
	executeCommand("init")
	executeCommand("todo", "who did it")
	executeCommand("begun", "1")

	path, _ := findTaskFile(1)
	tsk, _ := task.Parse(path)
	logs := sectionEntries(tsk.Body, "## Log")
	if len(logs) < 2 {
		t.Fatalf("want two log lines, got %v", logs)
	}
	for _, line := range logs {
		actor, rest := logLineActor(line)
		if actor != "agent:claude@mjolnir" {
			t.Errorf("log line has no actor: %q", line)
		}
		if strings.Contains(rest, "[by ") {
			t.Errorf("actor not stripped from %q", rest)
		}
	}
}

func TestOldLogLinesWithoutActorStillParse(t *testing.T) {
	actor, rest := logLineActor("- 2026-07-18T12:44:38Z: Created task")
	if actor != "" || rest != "- 2026-07-18T12:44:38Z: Created task" {
		t.Fatalf("old line misread: actor %q rest %q", actor, rest)
	}
	// brackets inside a message are not an actor
	if actor, _ := logLineActor("- 2026-07-18T12:44:38Z: Tagged [by hand] later"); actor != "" {
		t.Fatalf("mid-line brackets misread as actor %q", actor)
	}
	if got := sanitizeActor("a b]c"); got != "a-b-c" {
		t.Fatalf("sanitizeActor = %q", got)
	}
}

func TestDoctorFlagsDuplicateAndMissingKeys(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	writeKeyed(t, 1, "kaaaaa", "one")
	writeKeyed(t, 2, "kaaaaa", "two")

	out, _ := executeCommand("doctor")
	exitCode = 0
	if !strings.Contains(out, "duplicate_key") {
		t.Fatalf("doctor should flag a duplicate key:\n%s", out)
	}

	// a keyless task created after the scope began minting, as an older pin
	// would leave it. The marker alone dates the start: no keyed task needed.
	tasksPath, _ := tasksDir()
	for _, kt := range scanKeys(tasksPath) {
		os.Remove(kt.Path)
	}
	later := time.Now().Add(time.Hour)
	stripped := &task.Task{ID: 3, Title: "stripped", State: task.StateTodo, CreatedAt: later, UpdatedAt: later}
	if err := stripped.Write(filepath.Join(tasksPath, paddedFilename(3, "stripped"))); err != nil {
		t.Fatal(err)
	}
	out, _ = executeCommand("doctor")
	exitCode = 0
	if !strings.Contains(out, "key_missing") {
		t.Fatalf("doctor should flag a keyless task in a minting scope:\n%s", out)
	}
}

// pin #56 acceptance, on the two-clone harness: tasks minted in clones that
// cannot see each other have distinct keys, and a key still names the same
// task after the merge even though the local numbers collide.
func TestTwoClonesKeysSurviveMerge(t *testing.T) {
	cs := newCloneSet(t, "alice", "bob")

	cs.pin("alice", "todo", "Alice writes the parser")
	cs.commitAll("alice", "alice: add task")
	cs.pin("bob", "todo", "Bob fixes the build")
	cs.commitAll("bob", "bob: add task")

	keys := map[string]string{}
	for _, name := range []string{"alice", "bob"} {
		kts := scanKeys(filepath.Join(cs.dir(name), "tasks"))
		if len(kts) != 1 {
			t.Fatalf("%s: want one keyed task, got %v", name, kts)
		}
		keys[name] = kts[0].Key
	}
	if keys["alice"] == keys["bob"] {
		t.Fatalf("two clones minted the same key %s", keys["alice"])
	}

	cs.push("alice")
	if out, err := cs.pullMerge("bob"); err != nil {
		t.Fatalf("merge failed: %v\n%s", err, out)
	}

	// both numbers are 1 in bob's clone; the key is what still resolves
	for owner, slug := range map[string]string{"alice": "alice-writes-the-parser", "bob": "bob-fixes-the-build"} {
		var hit keyedTask
		for _, kt := range scanKeys(filepath.Join(cs.dir("bob"), "tasks")) {
			if kt.Key == keys[owner] {
				hit = kt
			}
		}
		if !strings.Contains(hit.Path, slug) {
			t.Errorf("key %s should still name %s after merge, got %q", keys[owner], slug, hit.Path)
		}
	}
}

func TestKeysCommandSwitchesMinting(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	executeCommand("keys", "off")
	executeCommand("todo", "born without")
	if key := keyOf(t, 1); key != "" {
		t.Fatalf("minting was off, got key %q", key)
	}
	executeCommand("keys", "on")
	executeCommand("todo", "born with")
	if key := keyOf(t, 2); len(key) != keyLength {
		t.Fatalf("minting was on, got key %q", key)
	}
	out, _ := executeCommand("keys")
	if !strings.Contains(out, "Key minting: on since ") || !strings.Contains(out, "1 of 2") {
		t.Fatalf("pin keys status:\n%s", out)
	}
}

// Review finding 6: a key held by two files resolved to whichever was walked
// first, so `pin done <key>` silently closed one of them.
func TestDuplicatedFullKeyIsRefusedNotGuessed(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	writeKeyed(t, 2, "kdupaa", "second")
	writeKeyed(t, 3, "kdupaa", "copy of second")

	if _, err := resolveTaskRef("kdupaa"); !errors.Is(err, errAmbiguousKey) {
		t.Fatalf("resolveTaskRef on a duplicated key: want ambiguous, got %v", err)
	}
	if _, err := resolveTaskRefExact("kdupaa"); !errors.Is(err, errAmbiguousKey) {
		t.Fatalf("resolveTaskRefExact on a duplicated key: want ambiguous, got %v", err)
	}
	before := snapshotTasks(t)
	for _, args := range [][]string{{"done", "kdupaa"}, {"note", "kdupaa", "x"}, {"todo", "kdupaa"}, {"tag", "kdupaa", "x"}} {
		exitCode = 0
		if _, err := executeCommand(args...); err == nil && exitCode == 0 {
			t.Errorf("pin %v should fail on a duplicated key", args)
		}
	}
	exitCode = 0
	if after := snapshotTasks(t); after != before {
		t.Fatalf("a duplicated key changed the store:\n%s", after)
	}
}

// Review finding 9: the fallback parser, used when the frontmatter is not
// valid YAML, dropped fields it did not know.
func TestLenientParseKeepsUnknownScalarFields(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	executeCommand("todo", "placeholder")
	path, _ := findTaskFile(1)
	raw, _ := os.ReadFile(path)
	// an unquoted colon in the title makes strict YAML fail, forcing the fallback
	broken := strings.Replace(string(raw), "title: placeholder", "title: y: has colon: unquoted\nfuture_field: keepme", 1)
	if err := os.WriteFile(path, []byte(broken), 0644); err != nil {
		t.Fatal(err)
	}
	key := keyOf(t, 1)
	executeCommand("note", "1", "rewritten through the fallback")
	after, _ := os.ReadFile(path)
	if !strings.Contains(string(after), "future_field: keepme") {
		t.Fatalf("the fallback parser dropped an unknown field on rewrite:\n%s", after)
	}
	if strings.Count(string(after), "key: ") != 1 || keyOf(t, 1) != key {
		t.Fatalf("the key must survive, once:\n%s", after)
	}
}

// The key scan is memoised per command and never carried into the next one.
func TestKeyScanCacheIsPerCommand(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	writeKeyed(t, 1, "kaaaaa", "one")
	if _, err := resolveTaskRef("kaaaaa"); err != nil {
		t.Fatal(err)
	}
	writeKeyed(t, 2, "kbbbbb", "two") // appears after the scan was cached
	if _, err := resolveTaskRef("kbbbbb"); err == nil {
		t.Fatal("expected the cached scan to be reused within one command")
	}
	executeCommand("keys") // any new command starts a fresh scan
	if id, err := resolveTaskRef("kbbbbb"); err != nil || id != 2 {
		t.Fatalf("a new command must see the new key: %d, %v", id, err)
	}
}
