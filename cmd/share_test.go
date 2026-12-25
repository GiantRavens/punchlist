package cmd

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
)

var (
	builtPinOnce sync.Once
	builtPinPath string
	builtPinErr  error
)

// buildPin compiles the pin binary once per test run, for the tests that need
// git to call a real hook. Call it BEFORE newCloneSet: the harness masks HOME,
// and a build under the masked HOME would start a cold Go cache inside it.
func buildPin(t *testing.T) string {
	t.Helper()
	builtPinOnce.Do(func() {
		dir, err := os.MkdirTemp("", "pin-test-bin-")
		if err != nil {
			builtPinErr = err
			return
		}
		builtPinPath = filepath.Join(dir, "pin")
		c := exec.Command("go", "build", "-o", builtPinPath, ".")
		c.Dir = ".."
		if out, err := c.CombinedOutput(); err != nil {
			builtPinErr = &exec.Error{Name: "go build: " + string(out), Err: err}
		}
	})
	if builtPinErr != nil {
		// no toolchain is a reason to skip; a build that fails is not, or the
		// hook test would pass by never running
		if _, lookErr := exec.LookPath("go"); lookErr != nil {
			t.Skipf("go toolchain not found: %v", lookErr)
		}
		t.Fatalf("cannot build pin for the hook test: %v", builtPinErr)
	}
	return builtPinPath
}

// statusPaths returns the paths git would consider for a commit: everything
// `git status` reports, untracked files listed one by one.
func statusPaths(cs *cloneSet, name string) []string {
	out := cs.git(name, "status", "--porcelain", "--untracked-files=all")
	var paths []string
	for _, line := range strings.Split(out, "\n") {
		if len(line) > 3 {
			paths = append(paths, strings.TrimSpace(line[3:]))
		}
	}
	return paths
}

// slugsOf reduces task file paths to "<folder/>slug", dropping the number or
// key that leads the file name, so a test can say where a ticket landed
// without knowing its random key.
func slugsOf(files []string) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		dir, name := filepath.Split(filepath.ToSlash(f))
		if i := strings.IndexByte(name, '-'); i >= 0 {
			name = name[i+1:]
		}
		out = append(out, dir+strings.TrimSuffix(name, ".md"))
	}
	sort.Strings(out)
	return out
}

// fileWithSlug returns the one task file in a clone whose name ends in slug.
func fileWithSlug(cs *cloneSet, name, slug string) string {
	cs.t.Helper()
	for _, f := range cs.taskFiles(name) {
		if strings.HasSuffix(f, "-"+slug+".md") {
			return "tasks/" + f
		}
	}
	cs.t.Fatalf("%s: no task file with slug %q in %v", name, slug, cs.taskFiles(name))
	return ""
}

func ticketPaths(paths []string) []string {
	var out []string
	for _, p := range paths {
		if strings.HasPrefix(p, "tasks/") {
			out = append(out, p)
		}
	}
	return out
}

// pin #57 acceptance 1: after --init no ticket is a commit candidate; after
// pin share ID exactly that one is.
func TestShareInitHoldsEveryTicketBackUntilNamed(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "todo", "first existing ticket")
	cs.pin("alice", "todo", "second existing ticket")
	cs.pin("alice", "todo", "third existing ticket")

	if got := ticketPaths(statusPaths(cs, "alice")); len(got) != 3 {
		t.Fatalf("before --init all three tickets are commit candidates, got %v", got)
	}

	// the dry run changes nothing
	out := cs.pin("alice", "share", "--init", "--dry-run")
	if !strings.Contains(out, "Would move 3") || !strings.Contains(out, "nothing changed") {
		t.Fatalf("dry run output:\n%s", out)
	}
	if got := cs.taskFiles("alice"); strings.Contains(strings.Join(got, " "), "private") {
		t.Fatalf("dry run moved files: %v", got)
	}

	cs.pin("alice", "share", "--init")
	if got := ticketPaths(statusPaths(cs, "alice")); len(got) != 0 {
		t.Fatalf("after --init no ticket may be a commit candidate, got %v", got)
	}
	for _, f := range cs.taskFiles("alice") {
		if !strings.HasPrefix(f, "private/") {
			t.Fatalf("ticket left outside private: %s", f)
		}
	}

	cs.pin("alice", "share", "2")
	got := ticketPaths(statusPaths(cs, "alice"))
	if len(got) != 1 || !strings.Contains(got[0], "002-second-existing-ticket") {
		t.Fatalf("after pin share 2 exactly that file is a candidate, got %v", got)
	}

	// a second --init is a no-op and exposes nothing
	cs.pin("alice", "share", "--init")
	if got := ticketPaths(statusPaths(cs, "alice")); len(got) != 1 {
		t.Fatalf("re-running --init changed the candidates: %v", got)
	}
	cs.assertNothingEscaped()
}

// pin #57 acceptance 2.
func TestShareRefusesTicketThatDependsOnPrivate(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "todo", "the private groundwork")
	cs.pin("alice", "todo", "the public part", "depends:1")
	cs.pin("alice", "share", "--init")

	out, ok := cs.pinTry("alice", "share", "2")
	if ok {
		t.Fatalf("share must refuse a ticket that depends on a private one:\n%s", out)
	}
	if got := cs.taskFiles("alice"); !strings.HasPrefix(got[1], "private/") {
		t.Fatalf("the refused ticket moved anyway: %v", got)
	}

	// sharing the dependency in the same command is allowed
	cs.pin("alice", "share", "1", "2")
	for _, f := range cs.taskFiles("alice") {
		if strings.HasPrefix(f, "private/") {
			t.Fatalf("both should be shared now: %v", cs.taskFiles("alice"))
		}
	}

	// and the dependency cannot then be pulled back out from under it
	if out, ok := cs.pinTry("alice", "private", "1"); ok {
		t.Fatalf("private must refuse a ticket a shared one depends on:\n%s", out)
	}
	cs.pin("alice", "private", "1", "2")
}

func TestShareRefusalNamesTheDependency(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	exec.Command("git", "init", "-q").Run()
	executeCommand("init")
	executeCommand("todo", "the private groundwork")
	executeCommand("todo", "the public part", "depends:1")
	root, _ := punchlistRoot()
	if err := runShareInit(root, visibilityPrivate, false); err != nil {
		t.Fatal(err)
	}
	err := runMoveVisibility(root, []int{2}, false, false, false)
	if err == nil {
		t.Fatal("want a refusal")
	}
	for _, want := range []string{"task 2 cannot be shared", "private task 1", "the private groundwork"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal should say %q, got: %v", want, err)
		}
	}
}

// pin #57 acceptance 3 and 4: the hook refuses a force-added private ticket,
// names the path, judges the index (not the worktree), and keeps running a
// hook that was there before it.
func TestHookRefusesStagedPrivateTicket(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice")

	// a hook the contributor already had: it must keep running
	hooks := filepath.Join(cs.dir("alice"), ".git", "hooks")
	if err := os.MkdirAll(hooks, 0755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(cs.base, "own-hook-ran")
	own := "#!/bin/sh\necho ran >> " + shellQuote(sentinel) + "\n"
	if err := os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte(own), 0755); err != nil {
		t.Fatal(err)
	}

	cs.pin("alice", "todo", "a secret plan")
	cs.pin("alice", "todo", "a public plan")
	cs.pin("alice", "share", "--init")
	cs.pin("alice", "share", "2")
	out := cs.pin("alice", "hooks", "install", "--pin", pinBin)
	if !strings.Contains(out, "Kept your existing hook") {
		t.Fatalf("install should say it kept the existing hook:\n%s", out)
	}
	// installing twice is harmless and does not chain the guard to itself
	cs.pin("alice", "hooks", "install", "--pin", pinBin)
	if raw, _ := os.ReadFile(filepath.Join(hooks, "pre-commit.local")); string(raw) != own {
		t.Fatalf("the contributor's hook was altered:\n%s", raw)
	}

	// the ordinary path: a normal add never picks the private ticket up
	cs.git("alice", "add", "-A")
	if staged := cs.git("alice", "diff", "--cached", "--name-only"); strings.Contains(staged, "private") {
		t.Fatalf("git add -A staged a private ticket:\n%s", staged)
	}
	cs.git("alice", "commit", "-m", "share one ticket")
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("the contributor's own hook did not run: %v", err)
	}

	// the accident the guard exists for
	private := "tasks/private/001-a-secret-plan.md"
	cs.git("alice", "add", "-f", private)
	// take the file out of the worktree: only the index still holds it, so a
	// guard that read the worktree would find nothing
	held := cs.read("alice", private)
	if err := os.Remove(filepath.Join(cs.dir("alice"), private)); err != nil {
		t.Fatal(err)
	}
	out, err := cs.gitTry("alice", "commit", "-m", "oops")
	if err == nil {
		t.Fatalf("the commit should have been refused:\n%s", out)
	}
	if !strings.Contains(out, private) {
		t.Fatalf("the refusal should name the path %s:\n%s", private, out)
	}
	if log := cs.git("alice", "log", "--oneline"); strings.Contains(log, "oops") {
		t.Fatalf("the refused commit landed anyway:\n%s", log)
	}

	// following the printed remedy clears it
	cs.git("alice", "rm", "--cached", "-q", "--", private)
	if err := os.WriteFile(filepath.Join(cs.dir("alice"), private), []byte(held), 0644); err != nil {
		t.Fatal(err)
	}
	cs.pin("alice", "note", "2", "a harmless change")
	cs.git("alice", "add", "-A")
	if out, err := cs.gitTry("alice", "commit", "-m", "harmless"); err != nil {
		t.Fatalf("a clean index should commit: %v\n%s", err, out)
	}

	// uninstall puts the contributor's hook back exactly
	cs.pin("alice", "hooks", "uninstall")
	if raw, _ := os.ReadFile(filepath.Join(hooks, "pre-commit")); string(raw) != own {
		t.Fatalf("uninstall did not restore the original hook:\n%s", raw)
	}
}

// The guard also catches a ticket that was committed before it was private,
// a deleted private ticket in the trash, and machine-local state.
func TestStagedGuardFindsEveryGuardedFolder(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "todo", "one")
	cs.pin("alice", "share", "--init")
	root := cs.dir("alice")
	for _, rel := range []string{".punchlist/local/index", ".trash/009-gone.md"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, rel)), 0755); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(root, rel), []byte("x\n"), 0644)
	}
	// an unrelated project's folder of the same name is not pin's business
	other := "vendor/thing/tasks/private/notes.md"
	os.MkdirAll(filepath.Dir(filepath.Join(root, other)), 0755)
	os.WriteFile(filepath.Join(root, other), []byte("x\n"), 0644)

	cs.git("alice", "add", "-f", "tasks/private", ".punchlist/local/index", ".trash/009-gone.md", other)
	findings, err := stagedPrivatePaths(root)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range findings {
		got = append(got, f.Path)
	}
	joined := strings.Join(got, " ")
	for _, want := range []string{"tasks/private/001-one.md", ".punchlist/local/index", ".trash/009-gone.md"} {
		if !strings.Contains(joined, want) {
			t.Errorf("guard missed %s; found %v", want, got)
		}
	}
	if strings.Contains(joined, "vendor/") {
		t.Errorf("guard flagged a folder that is not in a pin scope: %v", got)
	}
}

// pin #57 acceptance 5.
func TestListMarksPrivateAndJSONCarriesVisibility(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "todo", "kept to myself")
	cs.pin("alice", "todo", "for everyone")
	cs.pin("alice", "share", "--init")
	cs.pin("alice", "share", "2")

	out := cs.pin("alice", "ls")
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.Contains(line, "kept to myself") && !strings.Contains(line, "[private]"):
			t.Errorf("private ticket not marked: %q", line)
		case strings.Contains(line, "for everyone") && strings.Contains(line, "[private]"):
			t.Errorf("shared ticket marked private: %q", line)
		}
	}
	if !strings.Contains(out, "kept to myself") || !strings.Contains(out, "for everyone") {
		t.Fatalf("ls should show both together:\n%s", out)
	}

	var rows []struct {
		ID         int    `json:"id"`
		Visibility string `json:"visibility"`
	}
	if err := json.Unmarshal([]byte(cs.pin("alice", "ls", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	seen := map[int]string{}
	for _, r := range rows {
		seen[r.ID] = r.Visibility
	}
	if seen[1] != "private" || seen[2] != "shared" {
		t.Fatalf("ls --json visibility: %v", seen)
	}

	if out := cs.pin("alice", "ls", "--private"); !strings.Contains(out, "kept to myself") || strings.Contains(out, "for everyone") {
		t.Fatalf("ls --private:\n%s", out)
	}
	if out := cs.pin("alice", "ls", "--shared"); strings.Contains(out, "kept to myself") || !strings.Contains(out, "for everyone") {
		t.Fatalf("ls --shared:\n%s", out)
	}
	if out := cs.pin("alice", "show", "1"); !strings.Contains(out, "Visibility: private") {
		t.Fatalf("show should name the visibility:\n%s", out)
	}
}

func TestNewTicketsFollowTheScopeDefault(t *testing.T) {
	cs := newCloneSet(t, "alice")

	// before sharing there is no private folder to ask for
	if out, ok := cs.pinTry("alice", "todo", "--private", "too early"); ok {
		t.Fatalf("--private must fail in a scope that does not share:\n%s", out)
	}
	if len(cs.taskFiles("alice")) != 0 {
		t.Fatalf("the refused create left a file: %v", cs.taskFiles("alice"))
	}

	cs.pin("alice", "share", "--init")
	out := cs.pin("alice", "todo", "born under the default")
	if !strings.Contains(out, "Visibility: private") {
		t.Fatalf("create should say where the ticket went:\n%s", out)
	}
	cs.pin("alice", "todo", "--shared", "born shared on request")
	cs.pin("alice", "todo", "--private", "born private on request")
	if out, ok := cs.pinTry("alice", "todo", "--private", "--shared", "both"); ok {
		t.Fatalf("--private with --shared must fail:\n%s", out)
	}

	files := slugsOf(cs.taskFiles("alice"))
	want := []string{"born-shared-on-request", "private/born-private-on-request", "private/born-under-the-default"}
	if strings.Join(files, " ") != strings.Join(want, " ") {
		t.Fatalf("tickets landed in the wrong folders:\n got %v\nwant %v", files, want)
	}
	// numbers are one local sequence across both folders
	if out := cs.pin("alice", "ls", "--order", "id"); !strings.Contains(out, "1 TODO born under") || !strings.Contains(out, "3 TODO born private") {
		t.Fatalf("local numbers should run 1..3 across both folders:\n%s", out)
	}
	if out := cs.pin("alice", "doctor"); !strings.Contains(out, "all clean") {
		t.Fatalf("doctor after mixed creates:\n%s", out)
	}
}

func TestShareInitDefaultSharedAndMutationsFollowTheFile(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init", "--default", "shared")
	cs.pin("alice", "todo", "open by default")
	cs.pin("alice", "todo", "--private", "closed on request")
	if got := ticketPaths(statusPaths(cs, "alice")); len(got) != 1 || !strings.Contains(got[0], "open-by-default") {
		t.Fatalf("default shared: only the open ticket is a candidate, got %v", got)
	}
	// every by-id command still reaches a private ticket where it lies
	cs.pin("alice", "begun", "2")
	cs.pin("alice", "note", "2", "worked on in private")
	cs.pin("alice", "done", "2")
	if body := cs.read("alice", fileWithSlug(cs, "alice", "closed-on-request")); !strings.Contains(body, "worked on in private") || !strings.Contains(body, "state: DONE") {
		t.Fatalf("mutations did not land on the private file:\n%s", body)
	}
}

func TestPrivateWarnsThatHistoryKeepsACommittedTicket(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init", "--default", "shared")
	cs.pin("alice", "todo", "said too much")
	cs.commitAll("alice", "share a ticket")

	oldStderr := os.Stderr
	r, w, _ := os.Pipe()
	os.Stderr = w
	cs.pin("alice", "private", "1")
	w.Close()
	os.Stderr = oldStderr
	buf := make([]byte, 4096)
	n, _ := r.Read(buf)
	warning := string(buf[:n])
	if !strings.Contains(warning, "history") || !strings.Contains(warning, "every clone") {
		t.Fatalf("pin private on a committed ticket must say history keeps it, got: %q", warning)
	}
	// git now sees the shared copy as deleted and the private one not at all
	paths := statusPaths(cs, "alice")
	if len(paths) != 1 || !strings.HasPrefix(paths[0], "tasks/") || strings.Contains(paths[0], "private") || !strings.HasSuffix(paths[0], "-said-too-much.md") {
		t.Fatalf("want only the deletion of the shared file, got %v", paths)
	}
}

func TestDoctorFlagsSharedTicketDependingOnPrivate(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "todo", "groundwork")
	cs.pin("alice", "todo", "public part", "depends:1")
	cs.pin("alice", "share", "--init")
	// move it by hand, the way someone bypassing pin would
	root := cs.dir("alice")
	if err := os.Rename(filepath.Join(root, "tasks/private/002-public-part.md"), filepath.Join(root, "tasks/002-public-part.md")); err != nil {
		t.Fatal(err)
	}
	out, _ := cs.pinTry("alice", "doctor")
	if !strings.Contains(out, "private_dependency") {
		t.Fatalf("doctor should flag the shared ticket:\n%s", out)
	}

	// and a scope whose ignore line was lost
	gi := filepath.Join(root, ".gitignore")
	if err := os.WriteFile(gi, []byte(""), 0644); err != nil {
		t.Fatal(err)
	}
	out, _ = cs.pinTry("alice", "doctor")
	if !strings.Contains(out, "private_not_ignored") {
		t.Fatalf("doctor should flag a private folder git no longer ignores:\n%s", out)
	}
}

// The privacy case on the two-clone harness (pin #55 acceptance 2): what
// alice keeps private never reaches bob, and what she shares does.
func TestTwoClonesPrivateTicketsStayHome(t *testing.T) {
	cs := newCloneSet(t, "alice", "bob")
	cs.pin("alice", "share", "--init")
	cs.pin("alice", "todo", "alice's private worry")
	cs.pin("alice", "todo", "--shared", "the shared plan")
	cs.commitAll("alice", "start sharing")
	cs.push("alice")

	if out, err := cs.pullMerge("bob"); err != nil {
		t.Fatalf("bob could not pull: %v\n%s", err, out)
	}
	files := cs.taskFiles("bob")
	if got := slugsOf(files); len(got) != 1 || got[0] != "the-shared-plan" {
		t.Fatalf("bob should receive only the shared ticket, got %v", files)
	}
	// nothing about the private ticket is anywhere in what was pushed: not
	// in a file, a file name or a commit message, on any ref
	history := cs.gitIn(cs.remote, "log", "--all", "-p", "--stat")
	if strings.Contains(strings.ToLower(history), "worry") {
		t.Fatalf("the private ticket leaked into the remote's history:\n%s", history)
	}
	if !strings.Contains(history, "the shared plan") {
		t.Fatalf("the shared ticket should be in the remote's history")
	}
}

// A scope that shares records the oldest pin allowed to write it, and a pin
// older than that refuses instead of writing a ticket to the wrong folder.
func TestScopeRefusesAnOlderPin(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init")
	if raw := cs.read("alice", ".punchlist/collab.yaml"); !strings.Contains(raw, "min_pin: "+collabMinPin) || !strings.Contains(raw, "keys_since:") {
		t.Fatalf("share --init should record min_pin and turn keys on:\n%s", raw)
	}

	saved := Version
	defer func() { Version = saved }()

	Version = "1.4.0"
	cs.pin("alice", "todo", "written by a new enough pin")

	// a later pin raises the floor; this one must now stand down
	raw := cs.read("alice", ".punchlist/collab.yaml")
	raised := strings.Replace(raw, "min_pin: "+collabMinPin, "min_pin: 9.0.0", 1)
	if err := os.WriteFile(filepath.Join(cs.dir("alice"), ".punchlist/collab.yaml"), []byte(raised), 0644); err != nil {
		t.Fatal(err)
	}
	before := cs.taskFiles("alice")
	if err := checkMinPin(cs.dir("alice")); err == nil || !strings.Contains(err.Error(), "9.0.0") {
		t.Fatalf("want a refusal naming the needed version, got %v", err)
	}
	if out, ok := cs.pinTry("alice", "todo", "written by too old a pin"); ok {
		t.Fatalf("create should be refused:\n%s", out)
	}
	if after := cs.taskFiles("alice"); len(after) != len(before) {
		t.Fatalf("a refused pin still wrote: %v", after)
	}
	// reading is always allowed
	cs.pin("alice", "ls")

	for a, b := range map[string]string{"1.3.10": "1.4.0", "1.4": "1.4.1", "1.9.9": "2.0.0"} {
		if !versionLess(a, b) || versionLess(b, a) {
			t.Errorf("versionLess(%s, %s) wrong", a, b)
		}
	}
	if versionLess("1.4.0", "1.4") || versionLess("v1.4.0", "1.4.0") {
		t.Error("equal versions must not compare as less")
	}
}

// Review finding 1 (critical): pin compact wrote every renumbered file flat
// into tasks/, pulling tickets out of their folders. In a scope with shared
// numbers it must keep each ticket where it was; in a scope with local
// numbers it does not apply at all and must refuse.
func TestCompactKeepsFoldersAndRefusesLocalNumbers(t *testing.T) {
	teardown := setupTest(t)
	defer teardown()
	executeCommand("init")
	executeCommand("todo", "alpha one")
	executeCommand("todo", "beta two")
	executeCommand("todo", "gamma three")
	tasksPath, _ := tasksDir()
	sub := filepath.Join(tasksPath, "private")
	os.MkdirAll(sub, 0755)
	if err := os.Rename(filepath.Join(tasksPath, "003-gamma-three.md"), filepath.Join(sub, "003-gamma-three.md")); err != nil {
		t.Fatal(err)
	}
	executeCommand("del", "1")
	exitCode = 0
	if _, err := executeCommand("compact"); err != nil || exitCode != 0 {
		t.Fatalf("compact failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(sub, "002-gamma-three.md")); err != nil {
		t.Fatalf("compact must renumber a ticket inside its own folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tasksPath, "002-gamma-three.md")); err == nil {
		t.Fatal("compact moved a ticket out of its subfolder into tasks/")
	}

	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init")
	cs.pin("alice", "todo", "kept private")
	before := cs.taskFiles("alice")
	if out, ok := cs.pinTry("alice", "compact"); ok {
		t.Fatalf("compact must refuse where numbers are local:\n%s", out)
	}
	if after := cs.taskFiles("alice"); strings.Join(after, " ") != strings.Join(before, " ") {
		t.Fatalf("a refused compact moved files: %v", after)
	}
	// deleting a private ticket sends it to the trash, which git ignores
	cs.pin("alice", "del", "1")
	for _, p := range statusPaths(cs, "alice") {
		if strings.HasPrefix(p, ".trash/") {
			t.Fatalf("the trash is a commit candidate: %s", p)
		}
	}
}

// Review finding 3: on a case-insensitive disk `git add -f tasks/Private/x`
// reaches the private file and the index records that spelling.
func TestGuardIgnoresCaseAndFindsNestedScopes(t *testing.T) {
	for path, wantScope := range map[string]string{
		"tasks/private/x.md":            "",
		"tasks/Private/x.md":            "",
		"TASKS/PRIVATE/x.md":            "",
		"work/api/tasks/Private/x.md":   "work/api",
		"work/api/.Punchlist/Local/idx": "work/api",
	} {
		seg := "tasks/private/"
		if strings.Contains(strings.ToLower(path), ".punchlist") {
			seg = ".punchlist/local/"
		}
		scope, ok := scopePrefix(path, seg)
		if !ok || scope != wantScope {
			t.Errorf("scopePrefix(%q) = %q, %v; want %q, true", path, scope, ok, wantScope)
		}
	}
	if _, ok := scopePrefix("docs/mytasks/private/x.md", "tasks/private/"); ok {
		t.Error("a folder that merely ends in tasks/ is not a pin scope's tasks folder")
	}
	if !isPrivatePath("/r", "/r/tasks/Private/001-x.md") || isPrivatePath("/r", "/r/tasks/privateer/001-x.md") {
		t.Error("isPrivatePath must ignore case and match the whole folder name")
	}

	// a scope nested below the repo root: ignore lines and the guard both hold
	cs := newCloneSet(t, "alice")
	nested := filepath.Join(cs.dir("alice"), "work", "api")
	if err := os.MkdirAll(nested, 0755); err != nil {
		t.Fatal(err)
	}
	cs.clones["nested"] = nested
	cs.pin("nested", "init")
	cs.pin("nested", "todo", "nested secret")
	cs.pin("nested", "share", "--init")
	cs.git("alice", "add", "-A")
	if staged := cs.git("alice", "diff", "--cached", "--name-only"); strings.Contains(staged, "nested-secret") {
		t.Fatalf("a nested scope's private ticket was staged by git add -A:\n%s", staged)
	}
	cs.git("alice", "add", "-f", "work/api/tasks/private")
	findings, err := stagedPrivatePaths(cs.dir("alice"))
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || !strings.HasPrefix(findings[0].Path, "work/api/tasks/private/") || !strings.HasSuffix(findings[0].Path, "-nested-secret.md") {
		t.Fatalf("the guard missed a nested scope's private ticket: %v", findings)
	}
}

// Review finding 4: a shared ticket could be born depending on a private one.
func TestCreateRefusesSharedTicketDependingOnPrivate(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init")
	cs.pin("alice", "todo", "private groundwork")
	before := cs.taskFiles("alice")
	out, ok := cs.pinTry("alice", "todo", "--shared", "public part", "depends:1")
	if ok {
		t.Fatalf("create must refuse a shared ticket that depends on a private one:\n%s", out)
	}
	if after := cs.taskFiles("alice"); len(after) != len(before) {
		t.Fatalf("the refused create left a file: %v", after)
	}
	cs.pin("alice", "todo", "--private", "private follow-up", "depends:1")
}

// Review finding 8: the implicit state path (`pin blocked 1`), browse,
// doctor --fix and renumber take the lock through withProjectWriteLock,
// which did not check min_pin.
func TestEveryLockedWriteChecksMinPin(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init")
	root := cs.dir("alice")
	raw := cs.read("alice", ".punchlist/collab.yaml")
	if err := os.WriteFile(filepath.Join(root, ".punchlist/collab.yaml"), []byte(strings.Replace(raw, "min_pin: "+collabMinPin, "min_pin: 9.0.0", 1)), 0644); err != nil {
		t.Fatal(err)
	}
	saved := Version
	defer func() { Version = saved }()
	Version = "1.4.0"

	ran := false
	err := withProjectWriteLock(root, func() error { ran = true; return nil })
	if err == nil || ran || !strings.Contains(err.Error(), "9.0.0") {
		t.Fatalf("withProjectWriteLock must refuse before running the write: err %v, ran %v", err, ran)
	}
	if _, statErr := os.Stat(filepath.Join(root, ".punchlist", "write.lock")); statErr == nil {
		t.Fatal("a refused write left the lock held")
	}
}

// pin #79: a move is not work, so it leaves updated_at alone.
func TestSharingMovesKeepUpdatedAt(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "todo", "an old ticket")
	const stamp = "updated_at: 2026-09-01T12:00:00Z"
	old := filepath.Join("tasks", cs.taskFiles("alice")[0])
	raw := cs.read("alice", old)
	aged := regexp.MustCompile(`(?m)^updated_at: .*$`).ReplaceAllString(raw, stamp)
	if aged == raw {
		t.Fatalf("no updated_at to age:\n%s", raw)
	}
	if err := os.WriteFile(filepath.Join(cs.dir("alice"), old), []byte(aged), 0644); err != nil {
		t.Fatal(err)
	}

	for _, step := range []struct {
		args []string
		log  string
	}{
		{[]string{"share", "--init"}, "Moved to private (pin share --init)"},
		{[]string{"share", "1"}, "Shared: moved out of private"},
		{[]string{"private", "1"}, "Made private: moved out of the shared folder"},
	} {
		cs.pin("alice", step.args...)
		body := cs.read("alice", filepath.Join("tasks", cs.taskFiles("alice")[0]))
		if !strings.Contains(body, stamp) {
			t.Errorf("pin %v changed updated_at:\n%s", step.args, body)
		}
		if !strings.Contains(body, step.log) {
			t.Errorf("pin %v did not log the move:\n%s", step.args, body)
		}
	}
}
