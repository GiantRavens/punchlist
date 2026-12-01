package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// pin #53: the title changes in the frontmatter, the heading and the file
// name together, and the ticket keeps its identity.
func TestRetitle(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.as("alice", "todo", "--ticket", "fix the importer", "--problem", "it drops rows", "--approach", "stream it", "--acceptance", "no rows lost")
	cs.as("alice", "note", "1", "a note that stays")
	key := showJSON(cs, "alice", "1").Key

	out := cs.as("alice", "retitle", "1", "Stream the importer instead of loading it")
	if !strings.Contains(out, "retitled") {
		t.Fatalf("output:\n%s", out)
	}
	files := cs.taskFiles("alice")
	if len(files) != 1 || !strings.HasSuffix(files[0], "-stream-the-importer-instead-of-loading-it.md") || !strings.HasPrefix(files[0], "001-") {
		t.Fatalf("the file follows the title and keeps its number: %v", files)
	}
	raw := cs.read("alice", filepath.Join("tasks", files[0]))
	for _, want := range []string{"title: Stream the importer instead of loading it", "\n# Stream the importer instead of loading it\n", "it drops rows", "a note that stays", `Title changed from "fix the importer" to "Stream the importer instead of loading it"`} {
		if !strings.Contains(raw, want) {
			t.Fatalf("the ticket holds %q:\n%s", want, raw)
		}
	}
	if strings.Contains(raw, "# fix the importer") {
		t.Fatalf("the old heading is gone:\n%s", raw)
	}
	if st := showJSON(cs, "alice", "1"); st.Key != key || st.Title != "Stream the importer instead of loading it" {
		t.Fatalf("same ticket, new title: %+v", st)
	}
	if out, _ := cs.pinTry("alice", "doctor"); strings.Contains(out, "mismatch") {
		t.Fatalf("doctor is content:\n%s", out)
	}

	// --keep-file, refusals, and a second ticket in the way
	cs.as("alice", "retitle", "1", "Third title", "--keep-file")
	if got := cs.taskFiles("alice"); !strings.HasSuffix(got[0], "-stream-the-importer-instead-of-loading-it.md") {
		t.Fatalf("--keep-file leaves the name: %v", got)
	}
	if _, ok := cs.pinTry("alice", "retitle", "1", "  "); ok {
		t.Fatal("an empty title is refused")
	}
	if _, ok := cs.pinTry("alice", "retitle", "1", "two\nlines"); ok {
		t.Fatal("a title is one line")
	}
	if out := cs.as("alice", "retitle", "1", "Third title", "--keep-file"); !strings.Contains(out, "already") {
		t.Fatalf("a no-op says so:\n%s", out)
	}
}

// A ticket named by key keeps its key in the file name, and the way out of a
// credential in a title works: the retitle that takes it out is allowed even
// on a ticket that travels, and one that puts it in is not.
func TestRetitleInASharingScope(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init")
	cs.as("alice", "todo", "use "+fakeAWSKey+" for the bucket")
	key := showJSON(cs, "alice", "1").Key
	if out, ok := cs.pinTry("alice", "share", "1"); ok {
		t.Fatalf("the ticket cannot be shared as it is:\n%s", out)
	}
	cs.as("alice", "retitle", "1", "use the deploy key from the vault for the bucket")
	files := cs.taskFiles("alice")
	if len(files) != 1 || !strings.Contains(files[0], key+"-use-the-deploy-key") {
		t.Fatalf("named by its key and the new title: %v", files)
	}
	cs.as("alice", "share", "1")
	path := filepath.Join("tasks", cs.taskFiles("alice")[0])
	before := cs.read("alice", path)
	if out, ok := cs.pinTry("alice", "retitle", "1", "now with "+fakeGitHub); ok {
		t.Fatalf("a credential may not be retitled into a shared ticket:\n%s", out)
	}
	if cs.read("alice", path) != before || len(cs.taskFiles("alice")) != 1 {
		t.Fatal("the refused retitle changed something")
	}
}

// pin #51: removing the last note removes the heading too.
func TestNoteRmDropsAnEmptySection(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.as("alice", "todo", "a ticket")
	cs.as("alice", "note", "1", "first")
	cs.as("alice", "note", "1", "second")
	cs.as("alice", "note", "rm", "1", "1")
	raw := cs.read("alice", filepath.Join("tasks", cs.taskFiles("alice")[0]))
	if !strings.Contains(raw, "## Notes") || !strings.Contains(raw, "second") {
		t.Fatalf("one of two removed: the heading and the other stay:\n%s", raw)
	}
	cs.as("alice", "note", "rm", "1", "1")
	raw = cs.read("alice", filepath.Join("tasks", cs.taskFiles("alice")[0]))
	if strings.Contains(raw, "## Notes") || !strings.Contains(raw, "## Log") {
		t.Fatalf("the last note takes the heading with it:\n%s", raw)
	}
	// and a note can be added again
	cs.as("alice", "note", "1", "third")
	if raw := cs.read("alice", filepath.Join("tasks", cs.taskFiles("alice")[0])); !strings.Contains(raw, "## Notes") || !strings.Contains(raw, "third") {
		t.Fatalf("a new note brings the section back:\n%s", raw)
	}
}

// pins #31, #46, #48, #52: a mistyped command is not a task.
func TestBareWordIsNotATask(t *testing.T) {
	bin := buildPin(t)
	cs := newCloneSet(t, "alice")
	for word, suggestion := range map[string]string{"statsu": "", "lst": "pin ls", "shwo": "pin show", "evnets": "pin events", "nxet": "pin next", "fix": ""} {
		stdout, stderr, err := runSplit(cs, bin, "alice", word)
		if err == nil {
			t.Errorf("pin %s must not succeed:\n%s", word, stdout)
		}
		if !strings.Contains(stderr, "is not a command") || !strings.Contains(stderr, "pin todo "+word) {
			t.Errorf("pin %s: the refusal says how to make the task anyway:\n%s", word, stderr)
		}
		if suggestion != "" && !strings.Contains(stderr, "Did you mean:  "+suggestion+"\n") {
			t.Errorf("pin %s should suggest %q:\n%s", word, suggestion, stderr)
		}
	}
	stdout, _, err := runSplit(cs, bin, "alice", "help")
	if err != nil || !strings.Contains(stdout, "Available Commands") {
		t.Fatalf("pin help prints help (err %v):\n%s", err, stdout)
	}
	if stdout, _, err := runSplit(cs, bin, "alice", "help", "ls"); err != nil || !strings.Contains(stdout, "List tasks") {
		t.Fatalf("pin help ls prints that command's help (err %v):\n%s", err, stdout)
	}
	if got := cs.taskFiles("alice"); len(got) != 0 {
		t.Fatalf("none of that created a task: %v", got)
	}
	// a title that begins like a path is a title (pin #31)
	if stdout, stderr, err := runSplit(cs, bin, "alice", "todo", "/people: add the arc view"); err != nil || !strings.Contains(stdout, "Created task") {
		t.Fatalf("a title beginning with a slash: %v\n%s", err, stderr)
	}
	// what still works: a quoted title, and the explicit one-word form
	if _, _, err := runSplit(cs, bin, "alice", "fix the importer"); err != nil {
		t.Fatalf("a bare quoted title of several words is still a task: %v", err)
	}
	if _, _, err := runSplit(cs, bin, "alice", "todo", "statsu"); err != nil {
		t.Fatalf("pin todo WORD makes the one-word task: %v", err)
	}
	if got := cs.taskFiles("alice"); len(got) != 3 {
		t.Fatalf("three tasks: %v", got)
	}
}

// Review finding 1: git follows a ticket by its path. A retitle that renamed
// a shared ticket's file on one branch, with any edit on another, left the
// ticket in two files. A ticket that travels keeps its file name.
func TestRetitleOfASharedTicketKeepsTheFile(t *testing.T) {
	// hooks are installed by a built pin: installed in-process they would
	// record the test binary as pin, and every commit would run the tests
	bin := buildPin(t)
	cs := newCloneSet(t, "alice", "bob")
	cs.pin("alice", "share", "--init", "--default", "shared")
	if out, err := runBuiltPin(cs, bin, "alice", "hooks", "install"); err != nil {
		t.Fatalf("hooks install: %v\n%s", err, out)
	}
	cs.as("alice", "todo", "shared ticket one")
	cs.commitAll("alice", "a ticket")
	cs.push("alice")
	if _, err := cs.pullMerge("bob"); err != nil {
		t.Fatal(err)
	}
	if out, err := runBuiltPin(cs, bin, "bob", "hooks", "install"); err != nil {
		t.Fatalf("hooks install: %v\n%s", err, out)
	}
	before := cs.taskFiles("alice")

	out := cs.as("alice", "retitle", "1", "Alice renamed number one")
	if !strings.Contains(out, "keeps its name") {
		t.Fatalf("the command says the file stays:\n%s", out)
	}
	if got := cs.taskFiles("alice"); len(got) != 1 || got[0] != before[0] {
		t.Fatalf("a shared ticket keeps its file name: %v", got)
	}
	cs.commitAll("alice", "retitle")
	cs.push("alice")
	later()
	actAs(cs, "bob", "bob@test", "retitle", "1", "Bob's title for it")
	actAs(cs, "bob", "bob@test", "note", "1", "bob's note")
	cs.commitAll("bob", "bob's changes")
	if out, err := cs.pullMerge("bob"); err != nil {
		t.Fatalf("the two retitles and the note merge: %v\n%s", err, out)
	}
	files := cs.taskFiles("bob")
	if len(files) != 1 {
		t.Fatalf("one ticket, one file: %v", files)
	}
	raw := cs.read("bob", filepath.Join("tasks", files[0]))
	if !strings.Contains(raw, "title: Bob's title for it") || !strings.Contains(raw, "# Bob's title for it") || !strings.Contains(raw, "bob's note") {
		t.Fatalf("the later title stands, in the frontmatter and the heading, with the note:\n%s", raw)
	}
	if out, _ := cs.pinTry("bob", "doctor"); strings.Contains(out, "duplicate_") {
		t.Fatalf("no duplicate after the merge:\n%s", out)
	}
	// --rename-file is the explicit way
	cs.as("alice", "retitle", "1", "Renamed on purpose", "--rename-file")
	if got := cs.taskFiles("alice"); !strings.HasSuffix(got[0], "-renamed-on-purpose.md") {
		t.Fatalf("--rename-file renames: %v", got)
	}
}

// Review findings 2, 4 and 5.
func TestRetitleDetails(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init")
	// 2: a credential retitled in (private: allowed, warned) is not kept by
	// the log once it is retitled out
	cs.as("alice", "todo", "the bucket key")
	cs.as("alice", "retitle", "1", "use "+fakeAWSKey+" for the bucket")
	cs.as("alice", "retitle", "1", "use the vault key for the bucket")
	if raw := allText(cs, "alice"); strings.Contains(raw, fakeAWSKey) {
		t.Fatalf("the credential is gone from the ticket, its log included:\n%s", raw)
	}
	cs.as("alice", "share", "1")

	// 4: a "# " line under a description is not the title
	cs.as("alice", "todo", "second")
	path := filepath.Join(cs.dir("alice"), oneTicket(cs, "alice", "second"))
	raw, _ := os.ReadFile(path)
	text := strings.Replace(string(raw), "# second\n", "Some description\n\n# Not the title, a heading of mine\n\nmore\n", 1)
	if err := os.WriteFile(path, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
	cs.as("alice", "retitle", "2", "Second, renamed", "--keep-file")
	got, _ := os.ReadFile(path)
	if !strings.Contains(string(got), "# Not the title, a heading of mine") || !strings.Contains(string(got), "# Second, renamed\n") {
		t.Fatalf("the author's heading stays and the title goes on top:\n%s", got)
	}

	// 5: a heading out of line with the title is brought in line, not
	// reported as already right
	cs.as("alice", "todo", "Fix importer")
	path = filepath.Join(cs.dir("alice"), oneTicket(cs, "alice", "fix-importer"))
	raw, _ = os.ReadFile(path)
	if err := os.WriteFile(path, []byte(strings.Replace(string(raw), "# Fix importer\n", "# Fix importer crash on empty rows\n", 1)), 0644); err != nil {
		t.Fatal(err)
	}
	if out := cs.as("alice", "retitle", "3", "Fix importer"); strings.Contains(out, "already") {
		t.Fatalf("the heading differs, so there is something to do:\n%s", out)
	}
	if got, _ := os.ReadFile(path); !strings.Contains(string(got), "\n# Fix importer\n") {
		t.Fatalf("heading brought in line:\n%s", got)
	}
}

// Review findings 3, 7 and 8.
func TestBareWordAdvice(t *testing.T) {
	bin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.as("alice", "todo", "a ticket")
	cs.as("alice", "done", "1")
	_, stderr, err := runSplit(cs, bin, "alice", "1")
	if err == nil || strings.Contains(stderr, "pin todo 1") || !strings.Contains(stderr, "pin show 1") {
		t.Fatalf("a number is a ticket: the advice must not be the command that reopens it:\n%s", stderr)
	}
	if _, stderr, _ := runSplit(cs, bin, "alice", "./configure"); strings.Contains(stderr, "pin todo ./configure") {
		t.Fatalf("a path-like word: no advice that cannot work:\n%s", stderr)
	}
	for word, want := range map[string]string{"hlep": "pin help", "remove": "pin del", "list": "pin ls", "status": "pin ls"} {
		if _, stderr, _ := runSplit(cs, bin, "alice", word); !strings.Contains(stderr, "Did you mean:  "+want+"\n") {
			t.Errorf("pin %s should suggest %q:\n%s", word, want, stderr)
		}
	}
	if _, stderr, err := runSplit(cs, bin, "alice", "blocked"); err == nil || !strings.Contains(stderr, "missing title") {
		t.Fatalf("a state named alone is a create without a title:\n%s", stderr)
	}
	if stdout, _, err := runSplit(cs, bin, "alice", "HELP"); err != nil || !strings.Contains(stdout, "Available Commands") {
		t.Fatalf("pin HELP is help: %v\n%s", err, stdout)
	}
	if got := cs.taskFiles("alice"); len(got) != 1 {
		t.Fatalf("no task was made: %v", got)
	}
	if st := showJSON(cs, "alice", "1"); st.State != "DONE" {
		t.Fatalf("ticket 1 was not touched: %s", st.State)
	}
}
