package cmd

import (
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
