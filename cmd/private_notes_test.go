package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type shownNotes struct {
	Key          string   `json:"key"`
	Body         string   `json:"body"`
	PrivateNotes []string `json:"private_notes"`
}

func showNotes(cs *cloneSet, name, ref string) shownNotes {
	cs.t.Helper()
	out := cs.pin(name, "show", ref, "--json")
	var s shownNotes
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		cs.t.Fatalf("pin show --json: %v\n%s", err, out)
	}
	return s
}

// pin #67 acceptance 1, 2 and 3: a private note on a shared ticket shows
// locally and in --json; another clone gets the ticket without it; git never
// offers the notes file for a commit and the hook refuses it when forced;
// and the notes stay with the ticket through pin private and pin share.
func TestPrivateNotesStayHomeAndStayAttached(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice", "bob")
	cs.as("alice", "todo", "move the staging bucket")
	cs.pin("alice", "share", "--init")
	cs.pin("alice", "share", "1")
	cs.pin("alice", "hooks", "install", "--pin", pinBin)
	key := showJSON(cs, "alice", "1").Key

	cs.as("alice", "note", "1", "a note that travels with the ticket")
	out := cs.as("alice", "note", "--private", "1", "the bucket is acme-staging-7 on the internal account")
	if !strings.Contains(out, "private note") {
		t.Fatalf("pin should say the note is private:\n%s", out)
	}
	cs.as("alice", "note", "--private", "1", "a second line\n- that looks like a list item")

	// locally: in pin show, in --json, and marked in pin ls
	show := cs.pin("alice", "show", "1")
	if !strings.Contains(show, "Private notes (kept on this machine, never shared)") || !strings.Contains(show, "acme-staging-7") {
		t.Fatalf("pin show should print the private notes in their own section:\n%s", show)
	}
	notes := showNotes(cs, "alice", "1")
	if len(notes.PrivateNotes) != 2 || !strings.Contains(notes.PrivateNotes[0], "acme-staging-7") || !strings.Contains(notes.PrivateNotes[0], "[by alice@test]") {
		t.Fatalf("--json should carry the private notes under their own field: %+v", notes.PrivateNotes)
	}
	if strings.Contains(notes.Body, "acme-staging-7") {
		t.Fatal("a private note must never be written into the ticket")
	}
	if ls := cs.pin("alice", "ls"); !strings.Contains(ls, "[+private notes]") {
		t.Errorf("pin ls should mark a ticket that has private notes:\n%s", ls)
	}
	if listed := cs.pin("alice", "note", "ls", "--private", "1"); !strings.Contains(listed, "1. ") || !strings.Contains(listed, "2. ") {
		t.Errorf("pin note ls --private should number them:\n%s", listed)
	}

	// git never offers the notes file, and the ticket file does not hold it
	ticket := oneTicket(cs, "alice", "move-the-staging-bucket")
	if strings.Contains(cs.read("alice", ticket), "acme-staging-7") {
		t.Fatal("the shared ticket file holds the private note")
	}
	sidecar := filepath.Join("tasks", "private", "notes", key+".notes")
	if _, err := os.Stat(filepath.Join(cs.dir("alice"), sidecar)); err != nil {
		t.Fatalf("the notes should be in %s: %v", sidecar, err)
	}
	for _, p := range statusPaths(cs, "alice") {
		if strings.Contains(p, "notes") {
			t.Fatalf("git status offers the private notes for a commit: %s", p)
		}
	}
	cs.commitAll("alice", "share the ticket")
	cs.push("alice")

	// forced into the index, the hook refuses
	cs.git("alice", "add", "-f", sidecar)
	if out, err := cs.gitTry("alice", "commit", "-m", "oops"); err == nil || !strings.Contains(out, key+".notes") {
		t.Fatalf("a forced add of the notes file must be refused and named:\n%s", out)
	}
	cs.git("alice", "rm", "--cached", "-q", "--", sidecar)

	// another clone sees the ticket, and none of the private notes
	if out, err := cs.pullMerge("bob"); err != nil {
		t.Fatalf("bob pull: %v\n%s", err, out)
	}
	bobShow := cs.pin("bob", "show", key)
	if !strings.Contains(bobShow, "a note that travels with the ticket") || strings.Contains(bobShow, "acme-staging-7") || strings.Contains(bobShow, "Private notes") {
		t.Fatalf("another clone should get the ticket without the private notes:\n%s", bobShow)
	}
	if got := showNotes(cs, "bob", key).PrivateNotes; len(got) != 0 {
		t.Fatalf("another clone has private notes it should not: %v", got)
	}

	// through pin private and back, the notes stay with the key
	cs.pin("alice", "private", "1")
	if got := showNotes(cs, "alice", "1").PrivateNotes; len(got) != 2 {
		t.Fatalf("pin private lost the private notes: %v", got)
	}
	cs.pin("alice", "share", "1")
	if got := showNotes(cs, "alice", "1").PrivateNotes; len(got) != 2 {
		t.Fatalf("pin share lost the private notes: %v", got)
	}
	if strings.Contains(cs.read("alice", oneTicket(cs, "alice", "move-the-staging-bucket")), "acme-staging-7") {
		t.Fatal("sharing copied a private note into the ticket")
	}

	// removing one, then the other, leaves no file behind
	rm := cs.as("alice", "note", "rm", "--private", "1", "1")
	if !strings.Contains(rm, "acme-staging-7") {
		t.Errorf("rm should say what it removed:\n%s", rm)
	}
	if got := showNotes(cs, "alice", "1").PrivateNotes; len(got) != 1 || !strings.Contains(got[0], "a second line") || !strings.Contains(got[0], "that looks like a list item") {
		t.Fatalf("the other note should be whole, as one note: %v", got)
	}
	cs.as("alice", "note", "rm", "--private", "1", "1")
	if _, err := os.Stat(filepath.Join(cs.dir("alice"), sidecar)); err == nil {
		t.Error("an empty notes file should be removed")
	}
	if out, ok := cs.pinTry("alice", "note", "rm", "--private", "1", "1"); ok {
		t.Errorf("removing a note that is not there should fail:\n%s", out)
	}
}

func TestPrivateNotesEdges(t *testing.T) {
	// a scope that does not share has nowhere private to put a note
	plain := newCloneSet(t, "carol")
	plain.as("carol", "todo", "a ticket")
	before := treeOf(t, plain.dir("carol"))
	if out, ok := plain.pinTry("carol", "note", "--private", "1", "secret"); ok {
		t.Fatalf("a private note needs a sharing scope:\n%s", out)
	}
	if why, same := sameTree(before, treeOf(t, plain.dir("carol"))); !same {
		t.Fatalf("the refusal wrote something (%s)", why)
	}

	// notes whose ticket is gone are reported, not silently kept or dropped
	cs := newCloneSet(t, "alice")
	cs.as("alice", "todo", "short lived")
	cs.pin("alice", "share", "--init")
	cs.as("alice", "note", "--private", "1", "context for a ticket about to go")
	path := filepath.Join(cs.dir("alice"), oneTicket(cs, "alice", "short-lived"))
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	out, _ := cs.pinTry("alice", "doctor")
	if !strings.Contains(out, "private_notes_orphan") {
		t.Errorf("doctor should report notes whose ticket is gone:\n%s", out)
	}
	// and a notes file is never taken for a ticket
	if ls := cs.pin("alice", "ls"); strings.Contains(ls, "notes") && !strings.Contains(ls, "No matches") {
		t.Errorf("the notes file showed up as a ticket:\n%s", ls)
	}
}

// What the adversarial review of pin #67 found (2026-11-30), a test each.

// A ticket can arrive by a pull from anyone, and its key names a file. A key
// that is a path must never be followed: the note would land outside
// tasks/private/, where git offers it and the guard passes it.
func TestAKeyThatIsAPathIsNeverFollowed(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.as("alice", "todo", "an honest ticket")
	cs.pin("alice", "share", "--init")
	evil := "---\nid: 77\nkey: ../../../leaked\ntitle: a ticket from elsewhere\nstate: TODO\n" +
		"created_at: 2026-01-01T00:00:00Z\nupdated_at: 2026-01-01T00:00:00Z\n---\n\n# a ticket from elsewhere\n"
	os.WriteFile(filepath.Join(cs.dir("alice"), "tasks", "077-a-ticket-from-elsewhere.md"), []byte(evil), 0644)
	number := "77"
	before := treeOf(t, filepath.Dir(cs.dir("alice")))
	out, ok := cs.pinTry("alice", "note", "--private", number, "TRAVSECRET")
	if ok {
		t.Fatalf("a private note on a ticket whose key is a path must be refused:\n%s", out)
	}
	if why, same := sameTree(before, treeOf(t, filepath.Dir(cs.dir("alice")))); !same {
		t.Fatalf("the refused note was written somewhere (%s)", why)
	}
	// reading through such a key finds nothing, and writes nowhere
	if got := readPrivateNotes(cs.dir("alice"), "../../../leaked"); got != nil {
		t.Errorf("a path must not be read as a key: %v", got)
	}
	if err := writePrivateNotes(cs.dir("alice"), "../x", []privateNote{{text: "y", stamped: true}}); err == nil {
		t.Error("a path must not be written as a key")
	}
	// the ticket is still readable by its number, doctor names the fault,
	// and the key never reaches the number index
	if out, ok := cs.pinTry("alice", "show", number); !ok || !strings.Contains(out, "a ticket from elsewhere") {
		t.Fatalf("the ticket should still be readable: %s", out)
	}
	if out, _ := cs.pinTry("alice", "doctor"); !strings.Contains(out, "invalid_key") {
		t.Errorf("doctor should report the key:\n%s", out)
	}
	if index, _ := os.ReadFile(filepath.Join(cs.dir("alice"), ".punchlist", "local", "index")); strings.Contains(string(index), "..") {
		t.Errorf("a key that is a path reached the number index:\n%s", index)
	}
	for _, bad := range []string{"../x", "a/b", "ab", "UPPER.", "k7f3qa/..", ""} {
		if validKey(bad) {
			t.Errorf("%q must not pass as a key", bad)
		}
	}
	if !validKey("k7f3qa") || !validKey("K7F3QA") {
		t.Error("an ordinary key should pass")
	}
}

// With the ignore line gone a "private" note would be offered for the next
// commit: pin refuses to write it, and says how to put the line back.
func TestPrivateNoteIsRefusedWhenTheFolderIsNotIgnored(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.as("alice", "todo", "a ticket")
	cs.pin("alice", "share", "--init")
	ignore := filepath.Join(cs.dir("alice"), ".gitignore")
	raw, _ := os.ReadFile(ignore)
	os.WriteFile(ignore, []byte(strings.Replace(string(raw), "/tasks/private/\n", "", 1)), 0644)
	before := treeOf(t, cs.dir("alice"))
	out, ok := cs.pinTry("alice", "note", "--private", "1", "would leak")
	if ok {
		t.Fatalf("pin must not write a private note git would pick up:\n%s", out)
	}
	if why, same := sameTree(before, treeOf(t, cs.dir("alice"))); !same {
		t.Fatalf("the refused note was written (%s)", why)
	}
}

// Nothing in a notes file is dropped: a line someone typed above the notes,
// a blank line inside a note, and a copy a file syncer left when two
// machines both added a note while apart.
func TestNotesFileLosesNothing(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.as("alice", "todo", "a ticket")
	cs.pin("alice", "share", "--init")
	key := showJSON(cs, "alice", "1").Key
	cs.as("alice", "note", "--private", "1", "first paragraph\n\nsecond paragraph\n- a bullet")
	notes := showNotes(cs, "alice", "1").PrivateNotes
	if len(notes) != 1 || !strings.Contains(notes[0], "first paragraph [by alice@test]\n\nsecond paragraph\n- a bullet") {
		t.Fatalf("a note should come back as it was written, signed on its first line: %q", notes)
	}

	dir := filepath.Join(cs.dir("alice"), "tasks", "private", "notes")
	path := filepath.Join(dir, key+".notes")
	raw, _ := os.ReadFile(path)
	os.WriteFile(path, append([]byte("typed by hand above the notes\n"), raw...), 0600)
	os.WriteFile(filepath.Join(dir, key+".sync-conflict-20260101-000000-ABCDEFG.notes"),
		[]byte("- 2020-01-01T00:00:00Z: written on the other machine [by alice@other]\n"), 0600)

	notes = showNotes(cs, "alice", "1").PrivateNotes
	joined := strings.Join(notes, "\n---\n")
	for _, want := range []string{"typed by hand above the notes", "written on the other machine", "second paragraph"} {
		if !strings.Contains(joined, want) {
			t.Errorf("reading should show %q:\n%s", want, joined)
		}
	}
	if out, _ := cs.pinTry("alice", "doctor"); strings.Contains(out, "private_notes_orphan") {
		t.Errorf("a syncer's copy belongs to its ticket; it is not an orphan:\n%s", out)
	}
	// the next write folds the copy in and keeps every line
	cs.as("alice", "note", "--private", "1", "one more")
	final, _ := os.ReadFile(path)
	for _, want := range []string{"typed by hand above the notes", "written on the other machine", "second paragraph", "one more"} {
		if !strings.Contains(string(final), want) {
			t.Errorf("after a write the file should still hold %q:\n%s", want, final)
		}
	}
	if copies, _ := filepath.Glob(filepath.Join(dir, "*sync-conflict*")); len(copies) != 0 {
		t.Errorf("the copy should be gone once its notes are in the file: %v", copies)
	}
}

// What the second review pass on pin #67 found.

// An ignore rule does nothing for a file git already tracks. A notes file
// someone committed (forced) and that arrives by a pull is tracked here, and
// a note written into it would go out with the next `git commit -a`.
func TestPrivateNoteIsRefusedWhenGitTracksThePrivateFolder(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.as("alice", "todo", "a ticket")
	cs.pin("alice", "share", "--init")
	cs.pin("alice", "share", "1")
	key := showJSON(cs, "alice", "1").Key
	planted := filepath.Join("tasks", "private", "notes", key+".notes")
	os.MkdirAll(filepath.Dir(filepath.Join(cs.dir("alice"), planted)), 0755)
	os.WriteFile(filepath.Join(cs.dir("alice"), planted), []byte("- 2026-01-01T00:00:00Z: planted upstream [by mallory@x]\n"), 0644)
	cs.git("alice", "add", "-A")
	cs.git("alice", "add", "-f", planted)
	cs.git("alice", "commit", "-q", "-m", "a tracked notes file, as a pull would bring")

	before := treeOf(t, cs.dir("alice"))
	out, ok := cs.pinTry("alice", "note", "--private", "1", "VICTIMSECRET")
	if ok {
		t.Fatalf("pin must not write a private note into a file git tracks:\n%s", out)
	}
	if why, same := sameTree(before, treeOf(t, cs.dir("alice"))); !same {
		t.Fatalf("the refused note was written (%s)", why)
	}
	doc, _ := cs.pinTry("alice", "doctor")
	if !strings.Contains(doc, "private_tracked") {
		t.Fatalf("doctor should report that git tracks the private folder:\n%s", doc)
	}
	// following the remedy clears it
	cs.git("alice", "rm", "-r", "-q", "--cached", "--", "tasks/private")
	cs.git("alice", "commit", "-q", "-m", "untrack")
	if out, ok := cs.pinTry("alice", "note", "--private", "1", "now it is private"); !ok {
		t.Fatalf("once untracked, a private note should be written: %s", out)
	}
}

// A ticket file that is a symbolic link points at something pin did not put
// there. Writing through it would replace the link with the target's
// content, in a folder git tracks.
func TestPinDoesNotWriteThroughASymlinkedTicket(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.as("alice", "todo", "an honest ticket")
	outside := filepath.Join(cs.base, "outside.md")
	secret := "---\nid: 50\ntitle: someone else's private ticket\nstate: TODO\n" +
		"created_at: 2026-01-01T00:00:00Z\nupdated_at: 2026-01-01T00:00:00Z\n---\n\n# someone else's private ticket\n\nOUTSIDESECRET\n"
	os.WriteFile(outside, []byte(secret), 0644)
	link := filepath.Join(cs.dir("alice"), "tasks", "050-doc.md")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("cannot make a symlink here: %v", err)
	}
	for _, args := range [][]string{{"note", "50", "hello"}, {"done", "50"}, {"pri", "50", "1"}, {"tag", "50", "x"}} {
		cs.pinTry("alice", args...)
		info, err := os.Lstat(link)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("pin %s replaced the link with a file", strings.Join(args, " "))
		}
	}
	if got, _ := os.ReadFile(outside); string(got) != secret {
		t.Fatalf("pin wrote to the file the link points at:\n%s", got)
	}
	if out, _ := cs.pinTry("alice", "doctor"); !strings.Contains(out, "symlink_ticket") {
		t.Errorf("doctor should report the link:\n%s", out)
	}
}

// A ticket's text can come from anyone: what pin prints of it must not be
// able to drive the terminal.
func TestOutputCarriesNoTerminalEscapes(t *testing.T) {
	cs := newCloneSet(t, "alice")
	esc := "\x1b"
	cs.pin("alice", "todo", "red "+esc+"[31malert")
	cs.pin("alice", "note", "1", "body "+esc+"[5mblink")
	cs.pin("alice", "assign", "1", "who"+esc+"[0m")
	for _, args := range [][]string{{"ls"}, {"show", "1"}, {"search", "alert"}, {"doctor"}} {
		out, _ := cs.pinTry("alice", args...)
		if strings.Contains(out, esc) {
			t.Errorf("pin %s printed an escape character:\n%q", strings.Join(args, " "), out)
		}
		if args[0] != "doctor" && !strings.Contains(out, "alert") {
			t.Errorf("pin %s should still show the text itself:\n%q", strings.Join(args, " "), out)
		}
	}
	if got := stripControl("a\x1b[31mb\tc\nd\x07e"); got != "a[31mb\tc\nde" {
		t.Errorf("stripControl: %q", got)
	}
}
