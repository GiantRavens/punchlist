package cmd

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runSplit runs a built pin in a clone with stdout and stderr kept apart.
func runSplit(cs *cloneSet, bin, name string, args ...string) (stdout, stderr string, err error) {
	cs.t.Helper()
	c := exec.Command(bin, args...)
	c.Dir = cs.dir(name)
	c.Env = cs.gitEnv()
	var o, e bytes.Buffer
	c.Stdout, c.Stderr = &o, &e
	err = c.Run()
	return o.String(), e.String(), err
}

func allText(cs *cloneSet, name string) string {
	var b strings.Builder
	for _, f := range cs.taskFiles(name) {
		b.WriteString(f + "\n")
		b.WriteString(cs.read(name, filepath.Join("tasks", f)))
	}
	return b.String()
}

// pin #68 acceptance 1: a note with a token on a private ticket is written,
// with a warning on stderr that names the kind and never the token.
func TestNoteOnPrivateTicketWarnsAndWrites(t *testing.T) {
	bin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init")
	cs.pin("alice", "todo", "rotate the deploy token")

	stdout, stderr, err := runSplit(cs, bin, "alice", "note", "1", "the token is "+fakeGitHub)
	if err != nil {
		t.Fatalf("a note on a private ticket must be written: %v\n%s%s", err, stdout, stderr)
	}
	if !strings.Contains(allText(cs, "alice"), fakeGitHub) {
		t.Fatal("the note was not written")
	}
	if !strings.Contains(stderr, "Warning") || !strings.Contains(stderr, "GitHub") {
		t.Fatalf("stderr should warn and name the kind:\n%s", stderr)
	}
	if strings.Contains(stdout+stderr, fakeGitHub) {
		t.Fatal("the output holds the token")
	}
	if strings.Contains(stdout, "Warning") {
		t.Fatalf("the warning belongs on stderr, not stdout:\n%s", stdout)
	}

	// what is already there does not nag on a later, unrelated write
	_, stderr, err = runSplit(cs, bin, "alice", "note", "1", "a plain second note")
	if err != nil || strings.Contains(stderr, "Warning") {
		t.Fatalf("an old finding must not warn again: %v\n%s", err, stderr)
	}
}

// pin #68 acceptance 2: a born-shared ticket with a token in its title is
// refused, and nothing is left behind: no file, no number taken.
func TestCreateSharedWithTokenInTitleIsRefused(t *testing.T) {
	bin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init")
	before := cs.taskFiles("alice")

	stdout, stderr, err := runSplit(cs, bin, "alice", "todo", "--shared", "use "+fakeAWSKey+" for the bucket")
	if err == nil {
		t.Fatalf("a shared ticket with a credential in its title must be refused:\n%s%s", stdout, stderr)
	}
	if after := cs.taskFiles("alice"); len(after) != len(before) {
		t.Fatalf("the refused create left a file: %v", after)
	}
	if strings.Contains(stdout+stderr, fakeAWSKey) {
		t.Fatal("the refusal holds the credential")
	}
	if strings.Contains(stdout, "Created task") {
		t.Fatalf("stdout claims a task was created:\n%s", stdout)
	}
	// the number was not spent
	out := cs.pin("alice", "todo", "--shared", "a clean ticket")
	if !strings.Contains(out, "Created task 1:") {
		t.Fatalf("the refused create took a number:\n%s", out)
	}
}

// The same title on a private ticket is written, and the warning says the
// file name holds it. stdout still ends with the line other tools parse.
func TestCreatePrivateWithTokenWarnsAboutFileName(t *testing.T) {
	bin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init")
	stdout, stderr, err := runSplit(cs, bin, "alice", "todo", "--private", "bot "+fakeTelegram+" is down")
	if err != nil {
		t.Fatalf("a private ticket is its owner's: %v\n%s", err, stderr)
	}
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	if !strings.HasPrefix(lines[len(lines)-1], "Created task 1: ") {
		t.Fatalf("the last line of stdout must stay the Created line:\n%s", stdout)
	}
	if !strings.Contains(stderr, "file name") || strings.Contains(stderr, fakeTelegram) {
		t.Fatalf("stderr should mention the file name and not the token:\n%s", stderr)
	}
}

// A scope that does not share has no private folder: warn, and write.
func TestPlainScopeWarnsAndWrites(t *testing.T) {
	bin := buildPin(t)
	cs := newCloneSet(t, "alice")
	_, stderr, err := runSplit(cs, bin, "alice", "todo", "--ticket", "wire the hook", "--problem", "the hook "+fakeSlackHook+" is dead", "--approach", "replace it", "--acceptance", "it posts")
	if err != nil {
		t.Fatalf("create in a plain scope: %v\n%s", err, stderr)
	}
	if !strings.Contains(stderr, "Warning") || strings.Contains(stderr, fakeSlackHook) {
		t.Fatalf("want a warning without the text:\n%s", stderr)
	}
}

// Every command that puts typed text into a shared ticket refuses a
// credential and leaves the file as it was.
func TestTextCommandsRefuseOnSharedTicket(t *testing.T) {
	bin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init")
	cs.pin("alice", "todo", "--shared", "--ticket", "ship the thing", "--problem", "p", "--approach", "a", "--acceptance", "works")
	path := filepath.Join("tasks", cs.taskFiles("alice")[0])
	before := cs.read("alice", path)

	cases := [][]string{
		{"note", "1", "dsn " + fakeURL},
		{"problem", "1", "the key " + fakeSK + " leaked"},
		{"approach", "1", "--append", "call with " + fakeBearer},
		{"acceptance", "add", "1", "works with " + fakeGitLab},
		{"acceptance", "set", "1", "1", "works with " + fakeNpm},
		{"meta", "1", "token=" + fakeHF},
	}
	for _, args := range cases {
		stdout, stderr, err := runSplit(cs, bin, "alice", args...)
		if err == nil {
			t.Errorf("pin %s on a shared ticket must be refused:\n%s%s", args[0], stdout, stderr)
		}
		if got := cs.read("alice", path); got != before {
			t.Fatalf("pin %s changed the ticket although refused", args[0])
		}
		for _, secret := range []string{fakeURLSecret, fakeSK, fakeBearer, fakeGitLab, fakeNpm, fakeHF} {
			if strings.Contains(stdout+stderr, secret) {
				t.Errorf("pin %s printed the credential", args[0])
			}
		}
	}

	// a clean note still lands, and so does a state change
	cs.pin("alice", "note", "1", "the token lives in the vault under deploy/ci")
	cs.pin("alice", "begun", "1")
}

// A shared ticket that already holds a flagged line (pulled, or allowed) is
// not frozen by it: other writes go through, and an allowed text can be
// repeated in a note.
func TestExistingAndAllowedFindingsDoNotBlock(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init")
	cs.pin("alice", "todo", "document the example key")
	cs.pin("alice", "note", "1", "the docs use "+fakeAWSKey)
	cs.pin("alice", "share", "1", "--allow-flagged")
	if out, ok := cs.pinTry("alice", "note", "1", "still "+fakeAWSKey+" in the README"); !ok {
		t.Fatalf("an allowed text must be writable again:\n%s", out)
	}
	if out, ok := cs.pinTry("alice", "note", "1", "and now "+fakeGitHub); ok {
		t.Fatalf("a different credential is not covered by the allowance:\n%s", out)
	}
	cs.pin("alice", "note", "1", "plain")
}

// A private note is kept off the ticket, and still warned about.
func TestPrivateNoteWarns(t *testing.T) {
	bin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init")
	cs.pin("alice", "todo", "--shared", "ship it")
	stdout, stderr, err := runSplit(cs, bin, "alice", "note", "--private", "1", "pw "+fakeStripe)
	if err != nil {
		t.Fatalf("a private note is written: %v\n%s", err, stderr)
	}
	if !strings.Contains(stderr, "Warning") || strings.Contains(stdout+stderr, fakeStripe) {
		t.Fatalf("want a warning without the text:\n%s", stderr)
	}
}

// pin edit cannot refuse (the editor wrote the file); it says so afterwards.
func TestEditWarnsAfterTheEditorAddedACredential(t *testing.T) {
	bin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init")
	cs.pin("alice", "todo", "--shared", "ship it")
	editor := filepath.Join(cs.base, "editor.sh")
	script := "#!/bin/sh\nfor f; do last=\"$f\"; done\nprintf '\\nkey %s\\n' \"$FAKE\" >> \"$last\"\n"
	if err := os.WriteFile(editor, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	c := exec.Command(bin, "edit", "1")
	c.Dir = cs.dir("alice")
	c.Env = append(cs.gitEnv(), "EDITOR="+editor, "VISUAL="+editor, "PIN_EDITOR="+editor, "FAKE="+fakeGoogle)
	var e bytes.Buffer
	c.Stderr = &e
	if err := c.Run(); err != nil {
		t.Fatalf("pin edit: %v\n%s", err, e.String())
	}
	if !strings.Contains(e.String(), "Warning") || !strings.Contains(e.String(), "commit guard") {
		t.Fatalf("want a warning after the edit:\n%s", e.String())
	}
	if strings.Contains(e.String(), fakeGoogle) {
		t.Fatal("the warning holds the credential")
	}
}

// Review finding 1: tags and an assignee are typed text too. Unguarded, they
// put the credential on disk, after which the same credential in a note was
// "already there" and went through.
func TestTagAndAssignAreGuarded(t *testing.T) {
	bin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init", "--default", "shared")
	cs.pin("alice", "todo", "plain ticket")
	path := filepath.Join("tasks", cs.taskFiles("alice")[0])
	before := cs.read("alice", path)
	for _, args := range [][]string{
		{"tag", "1", fakeGitHub},
		{"tag", "set", "1", fakeAWSKey},
		{"assign", "1", fakeGitHub},
	} {
		stdout, stderr, err := runSplit(cs, bin, "alice", args...)
		if err == nil {
			t.Errorf("pin %v must be refused:\n%s%s", args[:2], stdout, stderr)
		}
		if strings.Contains(stdout+stderr, fakeGitHub) || strings.Contains(stdout+stderr, fakeAWSKey) {
			t.Errorf("pin %v printed the credential:\n%s%s", args[:2], stdout, stderr)
		}
		if cs.read("alice", path) != before {
			t.Fatalf("pin %v changed the ticket", args[:2])
		}
	}
	if out, ok := cs.pinTry("alice", "note", "1", "token "+fakeGitHub); ok {
		t.Fatalf("the note is still refused:\n%s", out)
	}
	cs.pin("alice", "tag", "1", "ui")
	cs.pin("alice", "assign", "1", "bob")
}

// Review finding 4: a private-key header quoted in one note took the next
// note into its "block" whenever that note held a long path, so the block's
// fingerprint changed and a clean note was refused.
func TestQuotedKeyHeaderDoesNotSwallowTheNextNote(t *testing.T) {
	hits := scanSecrets("- 2026-01-01T00:00:00Z: it starts with " + fakePEMHeader + " and is in the old repo\n" +
		"- 2026-01-02T00:00:00Z: see code/punchlist/cmd/secrets.go for the scanner\n")
	if len(hits) != 1 || hits[0].Line != 1 {
		t.Fatalf("the header line alone is the finding, got %+v", hits)
	}
	// a key pasted under the header with no END line is still one block
	key := fakePEMHeader + "\n" + strings.Repeat("b3BlbnNzaC1rZXktdjEAAAAA", 2) + "\n- " + strings.Repeat("QyNTUxOQAAACDx", 3) + "\n"
	if got := scanSecrets(key); len(got) != 3 {
		t.Fatalf("an unterminated key is taken whole, got %+v", got)
	}

	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init")
	cs.pin("alice", "todo", "rotate the deploy key")
	cs.pin("alice", "note", "1", "the leaked file starts with "+fakePEMHeader+" and is in the old repo")
	cs.pin("alice", "share", "1", "--allow-flagged")
	if out, ok := cs.pinTry("alice", "note", "1", "see code/punchlist/cmd/secrets.go for the scanner"); !ok {
		t.Fatalf("a clean note after an allowed header must be written:\n%s", out)
	}
}

// Review finding 5: the file name is made from the title, and the path is on
// the Created line. What the scan flags stays out of the name.
func TestFileNameLeavesOutWhatTheScanFlags(t *testing.T) {
	bin := buildPin(t)
	cs := newCloneSet(t, "alice")
	stdout, stderr, err := runSplit(cs, bin, "alice", "todo", "slack "+fakeSlack+" is down")
	if err != nil {
		t.Fatalf("a plain scope warns and writes: %v\n%s", err, stderr)
	}
	low := strings.ToLower(fakeSlack)
	if strings.Contains(strings.ToLower(stdout+stderr), low) {
		t.Fatalf("the output holds the token:\n%s%s", stdout, stderr)
	}
	for _, f := range cs.taskFiles("alice") {
		if strings.Contains(strings.ToLower(f), low) || strings.Contains(strings.ToLower(f), "1234567890") {
			t.Fatalf("the file name holds the token: %s", f)
		}
	}
	if !strings.Contains(stdout, "Created task 1: ") {
		t.Fatalf("stdout:\n%s", stdout)
	}
	// finding 7: the scope is in a git work tree and nothing ignores the file
	if !strings.Contains(stderr, "git does not ignore") {
		t.Fatalf("the warning should say git will carry the file:\n%s", stderr)
	}
}

// Review finding 6: an error that quotes its argument, and the commands used
// to take a credential back out, do not repeat it.
func TestErrorsAndRemovalsMaskCredentials(t *testing.T) {
	bin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "todo", "--ticket", "a ticket", "--problem", "p", "--approach", "a", "--acceptance", "works")
	stdout, stderr, err := runSplit(cs, bin, "alice", "acceptance", "add", "1", "line one\n"+fakeAWSKey+" second")
	if err == nil || strings.Contains(stdout+stderr, fakeAWSKey) {
		t.Fatalf("the validator's error must not quote the credential (err %v):\n%s%s", err, stdout, stderr)
	}
	if _, _, err := runSplit(cs, bin, "alice", "note", "1", "oops "+fakeAWSKey); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runSplit(cs, bin, "alice", "acceptance", "add", "1", "holds "+fakeGitHub); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err = runSplit(cs, bin, "alice", "note", "rm", "1", "1")
	if err != nil || strings.Contains(stdout+stderr, fakeAWSKey) || !strings.Contains(stdout, "Removed note 1") {
		t.Fatalf("note rm (err %v):\n%s%s", err, stdout, stderr)
	}
	stdout, stderr, err = runSplit(cs, bin, "alice", "acceptance", "rm", "1", "2")
	if err != nil || strings.Contains(stdout+stderr, fakeGitHub) {
		t.Fatalf("acceptance rm (err %v):\n%s%s", err, stdout, stderr)
	}
	if strings.Contains(allText(cs, "alice"), fakeAWSKey) || strings.Contains(allText(cs, "alice"), fakeGitHub) {
		t.Fatal("the removals did not take the text out")
	}
}

// pinProcess builds a pin process in a clone, acting as actor.
func pinProcess(bin string, cs *cloneSet, name, actor string, args ...string) *exec.Cmd {
	c := exec.Command(bin, args...)
	c.Dir = cs.dir(name)
	c.Env = append(cs.gitEnv(), "PIN_ACTOR="+actor)
	return c
}
