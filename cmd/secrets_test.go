package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Synthetic credentials, assembled at run time so this file never holds a
// string a scanner (ours, or a host's push protection) would stop.
var (
	fakeAWSKey     = "AKIA" + "IOSFODNN7" + "EXAMPLE"
	fakePEMHeader  = "-----BEGIN OPENSSH " + "PRIVATE KEY-----"
	fakeGitHub     = "ghp_" + strings.Repeat("a1B2", 9)
	fakeSlack      = "xoxb-" + "1234567890-abcdefghij"
	fakeBearer     = "Bearer " + "abC123dEf456Ghi789jKl012"
	fakeURLSecret  = "hunter2swordfish"
	fakeURL        = "postgres://svc:" + fakeURLSecret + "@db.internal:5432/app"
	fakeSK         = "sk-" + "ant-" + strings.Repeat("x9Y8", 10)
	fakeJWT        = "eyJ" + "hbGciOiJIUzI1NiJ9" + ".eyJ" + "zdWIiOiIxMjM0NTY3ODkwIn0" + ".SflKxwRJSMeKKF2QT4fwpM"
	fakeTelegram   = "123456789:" + "AA" + strings.Repeat("h", 33)
	fakeGoogle     = "AIza" + strings.Repeat("Sy0", 11) + "ab"
	fakeStripe     = "sk_" + "live_" + "0123456789abcdefABCDEF"
	fakeGitLab     = "glpat-" + "abcdefghij0123456789"
	fakeNpm        = "npm_" + strings.Repeat("a1b2c3", 6)
	fakeHF         = "hf_" + strings.Repeat("a1B2c3", 6)
	fakeSlackHook  = "https://hooks.slack.com/services/" + "T0123ABCD/B0123ABCD/" + strings.Repeat("z9", 12)
	fakePGPHeader  = "-----BEGIN PGP " + "PRIVATE KEY BLOCK-----"
	fakeRSAHeader  = "-----BEGIN RSA " + "PRIVATE KEY-----"
	fakeBareHeader = "-----BEGIN " + "PRIVATE KEY-----"
)

// Every rule fires on its own kind, and names it.
func TestScanSecretsFindsEachKind(t *testing.T) {
	cases := []struct{ text, rule string }{
		{fakeAWSKey, "aws-access-key-id"},
		{"key: " + fakePEMHeader, "private-key"},
		{fakePGPHeader, "private-key"},
		{fakeRSAHeader, "private-key"},
		{fakeBareHeader, "private-key"},
		{"token " + fakeGitHub + " in a note", "github-token"},
		{fakeSlack, "slack-token"},
		{fakeSlackHook, "slack-webhook"},
		{"Authorization: " + fakeBearer, "bearer-token"},
		{"dsn " + fakeURL, "url-password"},
		{fakeSK, "sk-api-key"},
		{fakeJWT, "jwt"},
		{"bot " + fakeTelegram, "telegram-bot-token"},
		{fakeGoogle, "google-api-key"},
		{fakeStripe, "stripe-live-key"},
		{fakeGitLab, "gitlab-token"},
		{fakeNpm, "npm-token"},
		{fakeHF, "huggingface-token"},
	}
	for _, c := range cases {
		hits := scanSecrets("first line\n" + c.text + "\nlast line")
		found := false
		for _, h := range hits {
			if h.Rule == c.rule {
				found = true
				if h.Line != 2 {
					t.Errorf("%s: reported on line %d, want 2", c.rule, h.Line)
				}
			}
		}
		if !found {
			t.Errorf("%s did not fire on its own kind (hits: %+v)", c.rule, hits)
		}
	}
}

// High confidence only: ordinary ticket prose must not be flagged, or people
// learn to reach for the override.
func TestScanSecretsLeavesProseAlone(t *testing.T) {
	prose := []string{
		"Rotate the AWS key in the vault; the id starts AKIA and is in 1Password.",
		"The bearer tokens/authorization-headers path needs a test.",
		"Send it as a Bearer token (see the auth doc).",
		"Connect with postgres://user:password@localhost:5432/app as in the README.",
		"Use https://$USER:$TOKEN@example.com/repo.git in CI.",
		"Template: https://<user>:<token>@host/path",
		"redis://default:****@cache:6379",
		"See https://example.com/a:b@c and mailto:someone@example.com",
		"commit 42b0479c990e02a5003785c4f9b2f4c38715c1234567890 fixed it",
		"the slug was this-is-a-task-sk-with-a-very-long-hyphenated-title-indeed",
		"ghp_short and xoxb- alone and sk-live are not tokens",
		"- 2026-11-30T15:04:24Z: State changed from TODO to BEGUN [by skip@host]",
		"key: kvnjdg",
		"scan_allow: [aws-access-key-id:0123456789ab, url-password:ba9876543210]",
		"The PRIVATE KEY header must never appear in a ticket.",
		"ssh user@host:/srv/path and scp file host:dir",
	}
	for _, line := range prose {
		if hits := scanSecrets(line); len(hits) > 0 {
			t.Errorf("flagged ordinary prose as %s: %q", hits[0].Label, line)
		}
	}
}

// The dry run prints the text; the secret is the one thing it withholds.
func TestMaskedTextWithholdsOnlyTheSecret(t *testing.T) {
	text := "title line\nthe dsn is " + fakeURL + " and the key " + fakeAWSKey + " too\nlast"
	out := maskedText(text, scanSecrets(text))
	for _, secret := range []string{fakeURLSecret, fakeAWSKey} {
		if strings.Contains(out, secret) {
			t.Fatalf("the masked text holds a secret:\n%s", out)
		}
	}
	for _, want := range []string{"title line", "the dsn is postgres://svc:", "@db.internal:5432/app and the key ", " too", "last", ">> 2 |", "   1 |"} {
		if !strings.Contains(out, want) {
			t.Errorf("masked text lost %q:\n%s", want, out)
		}
	}
}

// runBuiltPin runs the compiled pin in a clone and returns stdout and stderr
// together: a refusal is printed on stderr, and the test must see both
// streams to prove a secret reached neither.
func runBuiltPin(cs *cloneSet, bin, name string, args ...string) (string, error) {
	cs.t.Helper()
	c := exec.Command(bin, args...)
	c.Dir = cs.dir(name)
	c.Env = cs.gitEnv()
	out, err := c.CombinedOutput()
	return string(out), err
}

// handNote puts a note into a ticket the way an editor, or a pin older than
// 1.4.0, would: straight into the file. `pin note` refuses a credential on a
// ticket that travels (pin #68), and these tests are about what the later
// checks do when one got in anyway.
func handNote(cs *cloneSet, name, id, text string) {
	cs.t.Helper()
	var path string
	for _, line := range strings.Split(cs.pin(name, "show", id), "\n") {
		if rest, ok := strings.CutPrefix(line, "Path: "); ok {
			path = strings.TrimSpace(rest)
		}
	}
	if path == "" {
		cs.t.Fatalf("no path for ticket %s", id)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		cs.t.Fatal(err)
	}
	body := strings.TrimRight(string(raw), "\n") + "\n- 2026-01-02T03:04:05Z: " + text + "\n"
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		cs.t.Fatal(err)
	}
}

// lineOf is the 1-based line of a file that holds needle.
func lineOf(t *testing.T, path, needle string) int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, needle) {
			return i + 1
		}
	}
	t.Fatalf("%s does not hold the text looked for", path)
	return 0
}

// pin #66 acceptance 1: a ticket whose note holds a credential is refused,
// by ticket and line, with neither secret printed, and nothing moves.
func TestShareRefusesTicketHoldingCredential(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "todo", "rotate the deploy key")
	cs.pin("alice", "todo", "a clean one")
	cs.pin("alice", "share", "--init")
	cs.pin("alice", "note", "1", "the old id was "+fakeAWSKey+" before rotation")
	cs.pin("alice", "note", "1", "and the file began "+fakePEMHeader)

	private := filepath.Join(cs.dir("alice"), "tasks", "private", "001-rotate-the-deploy-key.md")
	before, err := os.ReadFile(private)
	if err != nil {
		t.Fatal(err)
	}
	awsLine := lineOf(t, private, fakeAWSKey)
	pemLine := lineOf(t, private, fakePEMHeader)

	// the clean ticket rides in the same command: a refusal moves nothing
	out, err := runBuiltPin(cs, pinBin, "alice", "share", "1", "2")
	if err == nil {
		t.Fatalf("the share should have been refused:\n%s", out)
	}
	for _, secret := range []string{fakeAWSKey, fakePEMHeader} {
		if strings.Contains(out, secret) {
			t.Fatalf("the refusal printed a secret:\n%s", out)
		}
	}
	for _, want := range []string{
		"task 1 cannot be shared",
		fmt.Sprintf("line %d looks like an AWS access key id", awsLine),
		fmt.Sprintf("line %d looks like a private key", pemLine),
		"nothing was moved",
		"--allow-flagged",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the refusal should say %q:\n%s", want, out)
		}
	}
	after, err := os.ReadFile(private)
	if err != nil {
		t.Fatalf("the flagged ticket left the private folder: %v", err)
	}
	if string(after) != string(before) {
		t.Fatal("a refused share changed the ticket")
	}
	if shared := ticketPaths(statusPaths(cs, "alice")); len(shared) != 0 {
		t.Fatalf("a refused share left tickets for git to pick up: %v", shared)
	}
}

// pin #66 acceptance 2: the dry run prints the whole text that would become
// shared, marks the flagged lines, and changes nothing.
func TestShareDryRunPrintsTheWholeText(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "todo", "move the staging bucket")
	cs.pin("alice", "share", "--init")
	cs.pin("alice", "note", "1", "an ordinary remark about the bucket")
	cs.pin("alice", "note", "1", "creds were "+fakeAWSKey+" at the time")

	private := filepath.Join(cs.dir("alice"), "tasks", "private", "001-move-the-staging-bucket.md")
	before, _ := os.ReadFile(private)

	out, err := runBuiltPin(cs, pinBin, "alice", "share", "1", "--dry-run")
	if err == nil {
		t.Fatalf("a dry run of a share that would be refused should exit non-zero:\n%s", out)
	}
	if strings.Contains(out, fakeAWSKey) {
		t.Fatalf("the dry run printed the secret:\n%s", out)
	}
	// every line of the ticket is there, apart from the withheld span
	for _, line := range strings.Split(strings.TrimSpace(string(before)), "\n") {
		if strings.Contains(line, fakeAWSKey) {
			line = line[:strings.Index(line, fakeAWSKey)]
		}
		if !strings.Contains(out, line) {
			t.Errorf("the dry run left out a line of the ticket: %q", line)
		}
	}
	for _, want := range []string{">>", "withheld]", "Dry run: nothing changed.", "the share would be refused", "1 line(s) flagged"} {
		if !strings.Contains(out, want) {
			t.Errorf("the dry run should say %q:\n%s", want, out)
		}
	}
	if after, _ := os.ReadFile(private); string(after) != string(before) {
		t.Fatal("the dry run changed the ticket")
	}

	// a clean ticket's dry run prints its text too, and succeeds
	cs.pin("alice", "todo", "nothing to hide here")
	out, err = runBuiltPin(cs, pinBin, "alice", "share", "2", "--dry-run")
	if err != nil {
		t.Fatalf("a clean dry run should succeed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "nothing to hide here") || !strings.Contains(out, "0 line(s) flagged") {
		t.Errorf("the clean dry run should print the ticket text:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(cs.dir("alice"), "tasks", "private")); err != nil {
		t.Fatal(err)
	}
	if shared := ticketPaths(statusPaths(cs, "alice")); len(shared) != 0 {
		t.Fatalf("a dry run shared something: %v", shared)
	}
}

// pin #66 acceptance 3: with the hook installed, a commit that stages a
// shared ticket holding a token is refused, and the check reads the staged
// blob, not the working file.
func TestHookRefusesStagedCredential(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "todo", "wire the webhook")
	cs.pin("alice", "share", "--init")
	cs.pin("alice", "share", "1")
	cs.pin("alice", "hooks", "install", "--pin", pinBin)
	cs.git("alice", "add", "-A")
	cs.git("alice", "commit", "-m", "share a clean ticket")

	// the token arrives after the share, which `pin share` never sees
	rel := "tasks/001-wire-the-webhook.md"
	path := filepath.Join(cs.dir("alice"), rel)
	clean, _ := os.ReadFile(path)
	handNote(cs, "alice", "1", "use "+fakeGitHub+" for now")
	line := lineOf(t, path, fakeGitHub)
	cs.git("alice", "add", rel)
	// put the working file back: only the index holds the token now, so a
	// guard that read the working tree would pass this commit
	if err := os.WriteFile(path, clean, 0644); err != nil {
		t.Fatal(err)
	}

	out, err := cs.gitTry("alice", "commit", "-m", "oops")
	if err == nil {
		t.Fatalf("the commit should have been refused:\n%s", out)
	}
	if strings.Contains(out, fakeGitHub) {
		t.Fatalf("the guard printed the token:\n%s", out)
	}
	for _, want := range []string{fmt.Sprintf("%s: line %d", rel, line), "GitHub token", "--allow-flagged"} {
		if !strings.Contains(out, want) {
			t.Errorf("the refusal should say %q:\n%s", want, out)
		}
	}
	if log := cs.git("alice", "log", "--oneline"); strings.Contains(log, "oops") {
		t.Fatalf("the refused commit landed anyway:\n%s", log)
	}

	// staging the clean file again clears it
	cs.git("alice", "add", rel)
	cs.pin("alice", "note", "1", "the token lives in the vault under deploy/webhook")
	cs.git("alice", "add", rel)
	if out, err := cs.gitTry("alice", "commit", "-m", "say where it lives"); err != nil {
		t.Fatalf("a ticket without a credential should commit: %v\n%s", err, out)
	}
}

// pin #66 acceptance 4: a ticket with no hit shares as before; the override
// shares a flagged one and records itself in the log; and it covers only the
// text that was looked at.
func TestOverrideSharesAFlaggedTicketAndIsRecorded(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "todo", "a clean one")
	cs.pin("alice", "todo", "document the example dsn")
	cs.pin("alice", "todo", "another flagged one")
	cs.pin("alice", "share", "--init")
	cs.pin("alice", "hooks", "install", "--pin", pinBin)
	cs.pin("alice", "note", "2", "the docs example is "+fakeURL+" and must stay")
	cs.pin("alice", "note", "3", "also "+fakeAWSKey)

	out := cs.pin("alice", "share", "1")
	if !strings.Contains(out, "Moved task 1") {
		t.Fatalf("a clean ticket should share as before:\n%s", out)
	}

	// one decision, one ticket
	if out, err := runBuiltPin(cs, pinBin, "alice", "share", "2", "3", "--allow-flagged"); err == nil || !strings.Contains(out, "exactly one") {
		t.Fatalf("--allow-flagged with two tickets should be refused: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(cs.dir("alice"), "tasks", "private", "002-document-the-example-dsn.md")); err != nil {
		t.Fatalf("the refused override moved the ticket: %v", err)
	}

	cs.pin("alice", "share", "2", "--allow-flagged")
	rel := "tasks/002-document-the-example-dsn.md"
	shared := cs.read("alice", rel)
	if !strings.Contains(shared, "Credential scan overridden (--allow-flagged) for 1 password in a URL") {
		t.Errorf("the override is not in the ticket's log:\n%s", shared)
	}
	if !strings.Contains(shared, "scan_allow:") || !strings.Contains(shared, "url-password:") {
		t.Errorf("the override is not recorded in the frontmatter:\n%s", shared)
	}
	logLine := ""
	for _, l := range strings.Split(shared, "\n") {
		if strings.Contains(l, "Credential scan overridden") {
			logLine = l
		}
	}
	if strings.Contains(logLine, fakeURLSecret) || !strings.Contains(logLine, "[by ") {
		t.Errorf("the log line should name the actor and not the text: %q", logLine)
	}

	// the guard honours the same decision, from the staged blob alone
	cs.git("alice", "add", "-A")
	if out, err := cs.gitTry("alice", "commit", "-m", "share two"); err != nil {
		t.Fatalf("the guard refused a ticket whose flag was overridden: %v\n%s", err, out)
	}
	if out := cs.pin("alice", "doctor"); strings.Contains(out, "credential_in_shared_ticket") {
		t.Errorf("doctor reports an overridden flag:\n%s", out)
	}

	// a credential added afterwards is a new question
	handNote(cs, "alice", "2", "and the real key is "+fakeAWSKey)
	cs.git("alice", "add", "-A")
	out, err := cs.gitTry("alice", "commit", "-m", "oops")
	if err == nil || !strings.Contains(out, "AWS access key id") {
		t.Fatalf("an override must not cover a credential added later: %v\n%s", err, out)
	}
	if strings.Contains(out, "password in a URL") {
		t.Errorf("the overridden line was reported again:\n%s", out)
	}
	if out, ok := cs.pinTry("alice", "doctor"); ok || !strings.Contains(out, "credential_in_shared_ticket") {
		t.Errorf("doctor should report the new credential in a shared ticket:\n%s", out)
	}

	// the same override, on a ticket that is already shared
	cs.pin("alice", "share", "2", "--allow-flagged")
	cs.git("alice", "add", "-A")
	if out, err := cs.gitTry("alice", "commit", "-m", "second override"); err != nil {
		t.Fatalf("an in-place override should clear the guard: %v\n%s", err, out)
	}
}

// With nothing pending the guard audits every tracked ticket, so the same
// command is the pull-request check: a credential that got past a clone with
// no hook is still caught in CI.
func TestStagedGuardAuditsTrackedTicketsWhenNothingIsPending(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "todo", "committed without a hook")
	cs.pin("alice", "share", "--init")
	cs.pin("alice", "share", "1")
	handNote(cs, "alice", "1", "slack "+fakeSlack)
	// a vendored folder that only looks like a scope is not pin's business
	other := filepath.Join(cs.dir("alice"), "vendor", "thing", "tasks", "notes.md")
	os.MkdirAll(filepath.Dir(other), 0755)
	os.WriteFile(other, []byte(fakeAWSKey+"\n"), 0644)
	cs.git("alice", "add", "-A")
	cs.git("alice", "commit", "-m", "no hook here")

	found, audited, err := stagedSecrets(cs.dir("alice"))
	if err != nil {
		t.Fatal(err)
	}
	if !audited {
		t.Fatal("with a clean index the guard should audit every tracked ticket")
	}
	if len(found) != 1 || found[0].Path != "tasks/001-committed-without-a-hook.md" || found[0].Hits[0].Rule != "slack-token" {
		t.Fatalf("the audit should find the one committed token and nothing else: %+v", found)
	}
	if found[0].Ref == "" {
		t.Error("the finding should carry the ticket's key or number for the remedy line")
	}

	// with something pending, only what the commit changes is judged
	cs.pin("alice", "todo", "--shared", "unrelated and clean")
	cs.git("alice", "add", "-A")
	found, audited, err = stagedSecrets(cs.dir("alice"))
	if err != nil {
		t.Fatal(err)
	}
	if audited || len(found) != 0 {
		t.Fatalf("a pending commit is judged on what it changes: audited %v, found %+v", audited, found)
	}
}

// What the first adversarial review of pin #66 found (2026-11-30), one
// regression test per finding.

// A hit inside another hit: the union is masked. Clipping the outer span to
// the inner one printed the tail of the password.
func TestMaskingCoversNestedAndAdjacentHits(t *testing.T) {
	tail := "TAILSECRET99"
	nested := "dsn postgres://svc:pre-" + fakeAWSKey + "-" + tail + "@db.internal/app end"
	out := maskedText(nested, scanSecrets(nested))
	for _, leak := range []string{fakeAWSKey, tail, "pre-"} {
		if strings.Contains(out, leak) {
			t.Fatalf("nested hits leaked %q:\n%s", leak, out)
		}
	}
	if !strings.Contains(out, "@db.internal/app end") || !strings.Contains(out, "dsn postgres://svc:") {
		t.Errorf("masking took more than the secret:\n%s", out)
	}

	// two tokens with one character between them: the delimiter that ends
	// the first also starts the second
	second := "AKIA" + "ABCDEFGHIJKLMNOP"
	adjacent := fakeAWSKey + " " + second
	if out := maskedText(adjacent, scanSecrets(adjacent)); strings.Contains(out, second) || strings.Contains(out, fakeAWSKey) {
		t.Fatalf("an adjacent token was left unmasked:\n%s", out)
	}

	// a password that holds an @ is taken whole
	at := "https://u:p@ssw0rdREAL@host.example/x"
	if out := maskedText(at, scanSecrets(at)); strings.Contains(out, "ssw0rdREAL") {
		t.Fatalf("a password holding an @ was half masked:\n%s", out)
	}
}

// A private key is its block, not its header: every line is withheld, and an
// override of a header quoted in prose does not cover a key pasted later
// under the same header.
func TestPrivateKeyIsScannedAsABlock(t *testing.T) {
	body1 := strings.Repeat("b3BlbnNzaC1rZXktdjEA", 3)
	body2 := strings.Repeat("QUJDREVGR0hJSktMTU5P", 3)
	end := "-----END OPENSSH " + "PRIVATE KEY-----"
	block := "intro\n" + fakePEMHeader + "\n" + body1 + "\n" + body2 + "\n" + end + "\nafter"
	hits := scanSecrets(block)
	out := maskedText(block, hits)
	for _, leak := range []string{body1, body2, "END OPENSSH"} {
		if strings.Contains(out, leak) {
			t.Fatalf("the dry run would print key material (%q):\n%s", leak, out)
		}
	}
	if !strings.Contains(out, "intro") || !strings.Contains(out, "after") {
		t.Errorf("the block swallowed ordinary lines:\n%s", out)
	}
	if got := describeHits(hits); got != "lines 2-5 look like a private key" {
		t.Errorf("a block should be reported once, as a range: %q", got)
	}

	// the same on one line, as `pin note` would store a pasted key
	oneLine := "- note: " + fakePEMHeader + " " + body1 + " " + end
	if out := maskedText(oneLine, scanSecrets(oneLine)); strings.Contains(out, body1) {
		t.Fatalf("a key pasted on one line was printed:\n%s", out)
	}

	// armor headers and the blank line of a PGP block belong to it
	pgp := fakePGPHeader + "\nVersion: GnuPG v2\n\n" + body1 + "\n-----END PGP " + "PRIVATE KEY BLOCK-----"
	if out := maskedText(pgp, scanSecrets(pgp)); strings.Contains(out, body1) {
		t.Fatalf("a PGP block body was printed:\n%s", out)
	}

	headerOnly := scanSecrets("the file began " + fakePEMHeader)
	if len(headerOnly) != 1 {
		t.Fatalf("a quoted header is one hit: %+v", headerOnly)
	}
	allowed := []string{headerOnly[0].Fingerprint}
	if rest := unallowedHits(scanSecrets("the file began "+fakePEMHeader), allowed); len(rest) != 0 {
		t.Fatalf("the override should cover the text it was given for: %+v", rest)
	}
	if rest := unallowedHits(scanSecrets(fakePEMHeader+"\n"+body1+"\n"+end), allowed); len(rest) == 0 {
		t.Fatal("allowing a quoted header allowed a whole key under the same header")
	}
}

// Shapes the first rule set missed.
func TestScanSecretsFindsAwkwardShapes(t *testing.T) {
	cases := []struct{ text, rule string }{
		{"in italics _" + fakeAWSKey + "_ here", "aws-access-key-id"},
		{"in italics _" + fakeGitHub + "_ here", "github-token"},
		{"`" + fakeAWSKey + "`", "aws-access-key-id"},
		{"redis://:" + fakeURLSecret + "@cache:6379", "url-password"},
		{"postgres://admin:$uperS3cretPw@db/app", "url-password"},
		{"postgres://admin:%21Hunter2Real@db/app", "url-password"},
		{"https://api.example.com/v1?api_key=9f8e7d6c5b4a3210&x=1", "url-query-secret"},
		{"https://example.com/login?user=a&password=Tr0ub4dor3x", "url-query-secret"},
		{"xapp-" + "1-A0123456789-1234567890123-abcdef0123456789", "slack-token"},
		{"xoxe-" + "1-abcdefghij0123456789", "slack-token"},
		{"title: rotate " + fakeAWSKey + " now", "aws-access-key-id"},
		{"Authorization: Bearer " + strings.Repeat("0123456789abcdef", 2), "bearer-token"},
	}
	for _, c := range cases {
		found := false
		for _, h := range scanSecrets(c.text) {
			found = found || h.Rule == c.rule
		}
		if !found {
			t.Errorf("%s missed: %q", c.rule, c.text)
		}
	}
}

// Prose the first rule set flagged.
func TestScanSecretsLeavesAwkwardProseAlone(t *testing.T) {
	prose := []string{
		"pull docker://alpine:3.19@sha256:" + strings.Repeat("ab12", 16),
		"see tasks/045-sk-hynix-2026-supply-constraint-tracking-notes.md",
		"the bearer src/auth/oauth2/token-handler path",
		"use Bearer authentication-per-rfc6750 here",
		"https://example.com/search?token=<your-token>&q=1",
		"https://example.com/cb?secret=$CLIENT_SECRET",
		"https://example.com/docs?key=overview-section",
		"ssh://git@github.com:22/owner/repo.git",
		"https://user:${PASSWORD}@example.com/",
	}
	for _, line := range prose {
		if hits := scanSecrets(line); len(hits) > 0 {
			t.Errorf("flagged ordinary prose as %s: %q", hits[0].Label, line)
		}
	}
}

// pin doctor quotes a stray Log line in its log_noise finding; a token on
// such a line must not be repeated there.
func TestDoctorDoesNotEchoACredential(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "todo", "stray line in the log")
	cs.pin("alice", "share", "--init")
	cs.pin("alice", "share", "1")
	path := filepath.Join(cs.dir("alice"), "tasks", "001-stray-line-in-the-log.md")
	raw, _ := os.ReadFile(path)
	if err := os.WriteFile(path, append(raw, []byte(fakeGitHub+"\n")...), 0644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"doctor"}, {"doctor", "--json"}} {
		out, _ := runBuiltPin(cs, pinBin, "alice", args...)
		if strings.Contains(out, fakeGitHub) || strings.Contains(out, fakeGitHub[:20]) {
			t.Fatalf("pin %s printed the token:\n%s", strings.Join(args, " "), out)
		}
		if !strings.Contains(out, "credential_in_shared_ticket") {
			t.Errorf("pin %s should report the credential:\n%s", strings.Join(args, " "), out)
		}
	}
}

// A credential in the title is in the file name too, so the path is not
// printed whole by the refusal, the dry run or the guard.
func TestCredentialInTitleIsNotPrintedThroughThePath(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "todo", "rotate "+fakeAWSKey+" now")
	cs.pin("alice", "share", "--init")
	leak := strings.ToLower(fakeAWSKey)

	for _, args := range [][]string{{"share", "1"}, {"share", "1", "--dry-run"}} {
		out, err := runBuiltPin(cs, pinBin, "alice", args...)
		if err == nil {
			t.Fatalf("pin %s should be refused:\n%s", strings.Join(args, " "), out)
		}
		if strings.Contains(strings.ToLower(out), leak) {
			t.Fatalf("pin %s printed the key, through the text or the file name:\n%s", strings.Join(args, " "), out)
		}
		if !strings.Contains(out, "in the title") {
			t.Errorf("pin %s should say the title holds it:\n%s", strings.Join(args, " "), out)
		}
	}

	// forced into the index, the guard names the ticket without the slug
	cs.git("alice", "add", "-f", "tasks/private")
	os.Rename(filepath.Join(cs.dir("alice"), "tasks", "private"), filepath.Join(cs.dir("alice"), "tasks", "moved"))
	cs.git("alice", "add", "-A")
	out, err := runBuiltPin(cs, pinBin, "alice", "doctor", "--staged")
	if err == nil || !strings.Contains(out, "AWS access key id") {
		t.Fatalf("the guard should refuse the staged ticket: %v\n%s", err, out)
	}
	if strings.Contains(strings.ToLower(out), leak) {
		t.Fatalf("the guard printed the key through the file name:\n%s", out)
	}
	if !strings.Contains(out, "001-[title withheld].md") {
		t.Errorf("the guard should still name the ticket by its number:\n%s", out)
	}
}

// A merge that git completes on its own runs pre-merge-commit, never
// pre-commit: the guard sits behind both, so a ticket with a credential
// committed in a clone without the hook is stopped at the merge.
func TestGuardChecksAMergeGitCompletesItself(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice", "bob")
	cs.pin("alice", "share", "--init", "--default", "shared")
	cs.commitAll("alice", "turn sharing on")
	cs.push("alice")
	if out, err := cs.pullMerge("bob"); err != nil {
		t.Fatalf("bob pull: %v\n%s", err, out)
	}

	// bob has no hook and commits a token
	cs.pin("bob", "todo", "bobs ticket")
	handNote(cs, "bob", "1", "deploy with "+fakeGitHub)
	cs.commitAll("bob", "a ticket with a token")
	cs.push("bob")

	out := cs.pin("alice", "hooks", "install", "--pin", pinBin)
	if !strings.Contains(out, "pre-merge-commit") {
		t.Fatalf("install should write the merge hook too:\n%s", out)
	}
	cs.pin("alice", "todo", "alices ticket")
	cs.commitAll("alice", "diverge")

	out, err := cs.pullMerge("alice")
	if err == nil {
		t.Fatalf("the merge should have been refused:\n%s", out)
	}
	if !strings.Contains(out, "GitHub token") || strings.Contains(out, fakeGitHub) {
		t.Fatalf("the merge refusal should name the kind and not the token:\n%s", out)
	}
	// alice did not write it and cannot recall it: the refusal says so, and
	// says how to back out or go on
	for _, want := range []string{"This is a merge", "git merge --abort", "--no-verify"} {
		if !strings.Contains(out, want) {
			t.Errorf("the merge refusal should say %q:\n%s", want, out)
		}
	}
	if out, err := cs.gitTry("alice", "commit", "--no-verify", "--no-edit"); err != nil {
		t.Fatalf("the merge should complete once the user decides: %v\n%s", err, out)
	}
	cs.git("alice", "reset", "-q", "--hard", "HEAD~1")
	if log := cs.git("alice", "log", "--oneline", "--merges"); strings.TrimSpace(log) != "" {
		t.Fatalf("the refused merge was recorded anyway:\n%s", log)
	}

	// status knows a half install (a pin that wrote only pre-commit)
	hooks := filepath.Join(cs.dir("alice"), ".git", "hooks")
	os.Remove(filepath.Join(hooks, "pre-merge-commit"))
	if out, ok := cs.pinTry("alice", "hooks"); ok || !strings.Contains(out, "partly installed") {
		t.Errorf("pin hooks should report a guard that does not cover merges:\n%s", out)
	}
	cs.pin("alice", "hooks", "install", "--pin", pinBin)
	cs.pin("alice", "hooks", "uninstall")
	for _, name := range guardHooks {
		if _, err := os.Stat(filepath.Join(hooks, name)); err == nil {
			t.Errorf("uninstall left %s behind", name)
		}
	}
}

// An unmerged ticket has no stage-0 entry, and git answers "<name> missing";
// a name with a space in it must not be read as a blob header.
func TestStagedBlobsSkipsAMissingPathWithASpace(t *testing.T) {
	cs := newCloneSet(t, "alice")
	blobs, err := stagedBlobs(cs.dir("alice"), []string{"tasks/sp ace.md", ".punchlist/config.yaml"})
	if err != nil {
		t.Fatalf("a path with no index entry is skipped, not an error: %v", err)
	}
	if _, ok := blobs["tasks/sp ace.md"]; ok {
		t.Error("a missing path produced a blob")
	}
	if blobs[".punchlist/config.yaml"] == "" {
		t.Error("the blob after a missing one was lost")
	}
	if _, err := stagedBlobs(cs.dir("alice"), []string{"tasks/a\nb.md"}); err == nil {
		t.Error("a path that cannot be asked for must be an error, not a silent skip")
	}
}

// Naming a ticket that is already shared and flagged is not a quiet success,
// and the override in a scope that does not share says what it did.
func TestShareOfAnAlreadySharedFlaggedTicketIsRefused(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "todo", "shared then flagged")
	cs.pin("alice", "todo", "depends on nothing")
	cs.pin("alice", "share", "--init")
	cs.pin("alice", "share", "1")
	handNote(cs, "alice", "1", "key "+fakeAWSKey)
	for _, args := range [][]string{{"share", "1"}, {"share", "1", "--dry-run"}} {
		if out, ok := cs.pinTry("alice", args...); ok {
			t.Errorf("pin %s on a shared, flagged ticket should fail:\n%s", strings.Join(args, " "), out)
		}
	}

	// a scope that tracks its tickets without `pin share --init`
	plain := newCloneSet(t, "carol")
	plain.pin("carol", "todo", "nothing flagged")
	out := plain.pin("carol", "share", "1", "--allow-flagged")
	if strings.Contains(out, "already shared") || !strings.Contains(out, "nothing to override") {
		t.Errorf("the override on a clean ticket should say there was nothing to override:\n%s", out)
	}
	if _, ok := plain.pinTry("carol", "share", "1"); ok {
		t.Error("pin share without --init must still refuse in a scope that does not share")
	}
}

// What the second review pass found (2026-11-30).

// A key is the key however it is dressed: as a code literal, a list, a table
// cell, with a short last line, or longer than any sane bound on prose.
func TestPrivateKeyBlockIsTakenWhateverItLooksLike(t *testing.T) {
	end := "-----END RSA " + "PRIVATE KEY-----"
	body := strings.Repeat("TUlJRXZRSUJBREFOQmdr", 3)
	short := "SHORTTAILabc="
	dressed := map[string]string{
		"code literal": "key = \"" + fakeRSAHeader + "\\n\" +\n  \"" + body + "\\n\" +\n  \"" + short + "\\n\" +\n  \"" + end + "\"",
		"list items":   fakeRSAHeader + "\n  - " + body + "\n  1. " + body + "\n" + short + "\n" + end,
		"table cells":  "| " + fakeRSAHeader + " |\n| " + body + " |\n| " + short + " |\n| " + end + " |",
		"no end line":  fakeRSAHeader + "\n  \"" + body + "\" +\n  - " + body + "\nordinary prose follows",
	}
	for name, text := range dressed {
		out := maskedText("before\n"+text+"\nafter", scanSecrets("before\n"+text+"\nafter"))
		if strings.Contains(out, body) {
			t.Errorf("%s: the key body was printed:\n%s", name, out)
		}
		if name != "no end line" && (strings.Contains(out, short) || strings.Contains(out, "END RSA")) {
			t.Errorf("%s: the tail of the key was printed:\n%s", name, out)
		}
		if !strings.Contains(out, "before") || !strings.Contains(out, "after") {
			t.Errorf("%s: the block swallowed the lines around it:\n%s", name, out)
		}
	}
	if out := maskedText(dressed["no end line"], scanSecrets(dressed["no end line"])); !strings.Contains(out, "ordinary prose follows") {
		t.Errorf("a block with no END line ran on into prose:\n%s", out)
	}

	// 500 lines of body: the whole of it, not the first 400
	long := fakeRSAHeader + "\n" + strings.Repeat(body+"\n", 499) + "LASTLINEOFTHEKEYabcd0123\n" + end
	if out := maskedText(long, scanSecrets(long)); strings.Contains(out, body) || strings.Contains(out, "LASTLINEOFTHEKEY") {
		t.Error("a long key was only partly withheld")
	}

	// allowing a header quoted in prose does not allow a dressed key later
	quoted := scanSecrets(fakeRSAHeader + "\nand then some prose about it")
	if len(quoted) != 1 {
		t.Fatalf("a header followed by prose is one hit: %+v", quoted)
	}
	later := scanSecrets(fakeRSAHeader + "\n  \"" + body + "\\n\" +\n  \"" + end + "\"")
	if rest := unallowedHits(later, []string{quoted[0].Fingerprint}); len(rest) == 0 {
		t.Fatal("allowing a quoted header allowed a key pasted as a code literal under it")
	}

	// a commit hash on the line after a quoted header is not the key
	hash := scanSecrets("mentions " + fakeRSAHeader + "\n42b0479c990e02a5003785c4f9b2f4c38715c123\nmore")
	if len(hash) != 1 {
		t.Errorf("a commit hash after a quoted header was taken as key material: %+v", hash)
	}
}

func TestScanSecretsSecondPassProse(t *testing.T) {
	prose := []string{
		"apt install xapp-status-icon xapp-symbolic-icons",
		"redirect to /login?next=/x&auth=oauth2-flow",
		"cc https://example.com:8443,ops@example.com about it",
		"https://example.com/cb?token=see-the-docs-page",
	}
	for _, line := range prose {
		if hits := scanSecrets(line); len(hits) > 0 {
			t.Errorf("flagged ordinary prose as %s: %q", hits[0].Label, line)
		}
	}
	// the same secret has the same fingerprint at the end of a sentence
	a := scanSecrets("see https://x.example/v1?api_key=9f8e7d6c5b4a3210")
	b := scanSecrets("(see https://x.example/v1?api_key=9f8e7d6c5b4a3210).")
	if len(a) != 1 || len(b) != 1 || a[0].Fingerprint != b[0].Fingerprint {
		t.Errorf("closing punctuation changed what was matched: %+v vs %+v", a, b)
	}
}

// Doctor shortens what it quotes; it must mask first, or the cut leaves the
// head of a token on the screen.
func TestDoctorMasksBeforeItTruncates(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "todo", "a title that will diverge")
	path := filepath.Join(cs.dir("alice"), "tasks", "001-a-title-that-will-diverge.md")
	raw, _ := os.ReadFile(path)
	changed := strings.Replace(string(raw), "# a title that will diverge", "# a long heading that runs on and then "+fakeGitHub, 1)
	if changed == string(raw) {
		t.Fatal("the fixture has no H1 to change")
	}
	os.WriteFile(path, []byte(changed), 0644)
	out, _ := runBuiltPin(cs, pinBin, "alice", "doctor")
	if !strings.Contains(out, "title_divergence") {
		t.Fatalf("the fixture should produce title_divergence:\n%s", out)
	}
	if strings.Contains(out, fakeGitHub[:8]) {
		t.Fatalf("doctor printed the head of the token:\n%s", out)
	}
}

// As a hook with nothing pending the guard has nothing to judge: an empty
// commit is not refused for what an earlier commit carried. By hand, or in
// CI, the same state is audited.
func TestHookWithNothingPendingDoesNotAudit(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "todo", "--shared", "carried in already")
	cs.pin("alice", "note", "1", "slack "+fakeSlack)
	cs.commitAll("alice", "before the hook existed")
	cs.pin("alice", "hooks", "install", "--pin", pinBin)
	if out, err := cs.gitTry("alice", "commit", "--allow-empty", "-m", "empty"); err != nil {
		t.Fatalf("an empty commit was refused for an earlier commit's content: %v\n%s", err, out)
	}
	if out, err := runBuiltPin(cs, pinBin, "alice", "doctor", "--staged"); err == nil || !strings.Contains(out, "Slack token") {
		t.Fatalf("run by hand, the same state should be audited and refused: %v\n%s", err, out)
	}
}

// What the third review pass found (2026-11-30).

// Two mentions of the key format in prose are not a key. With the header in
// the title and an END line in a note, the "block" between them was the
// ticket's own frontmatter and log: recording the override changed the text
// it had fingerprinted, so the override could never hold.
func TestProseMentionsOfTheKeyFormatAreNotABlock(t *testing.T) {
	pinBin := buildPin(t)
	cs := newCloneSet(t, "alice")
	end := "-----END OPENSSH " + "PRIVATE KEY-----"
	cs.pin("alice", "todo", "document the "+fakePEMHeader+" header rule")
	cs.pin("alice", "share", "--init")
	cs.pin("alice", "hooks", "install", "--pin", pinBin)
	cs.pin("alice", "note", "1", "a block closes with "+end+" in the docs")

	out, _ := runBuiltPin(cs, pinBin, "alice", "share", "1", "--dry-run")
	if !strings.Contains(out, "updated_at:") || !strings.Contains(out, "state:") {
		t.Fatalf("the dry run withheld the ticket's own frontmatter as key material:\n%s", out)
	}
	cs.pin("alice", "share", "1", "--allow-flagged")
	cs.git("alice", "add", "-A")
	if out, err := cs.gitTry("alice", "commit", "-m", "docs about the format"); err != nil {
		t.Fatalf("the override did not hold: %v\n%s", err, out)
	}
	// and it keeps holding when pin rewrites the ticket
	cs.pin("alice", "note", "1", "one more remark")
	cs.pin("alice", "begun", "1")
	cs.git("alice", "add", "-A")
	if out, err := cs.gitTry("alice", "commit", "-m", "later changes"); err != nil {
		t.Fatalf("the override was lost when pin rewrote the ticket: %v\n%s", err, out)
	}

	// notes between two mentions stay readable in the dry run
	text := "- a: mentions " + fakeRSAHeader + "\n- b: an ordinary note\n- c: another one\n- d: and -----END RSA " + "PRIVATE KEY----- closes it"
	if masked := maskedText(text, scanSecrets(text)); !strings.Contains(masked, "an ordinary note") || !strings.Contains(masked, "another one") {
		t.Errorf("ordinary notes between two mentions were withheld:\n%s", masked)
	}

	// a key pasted double-spaced with no END line is still taken whole
	body := strings.Repeat("TUlJRXZRSUJBREFOQmdr", 3)
	spaced := fakeRSAHeader + "\n\n" + body + "\n\n" + body + "x\n\nprose after"
	if masked := maskedText(spaced, scanSecrets(spaced)); strings.Contains(masked, body) || !strings.Contains(masked, "prose after") {
		t.Errorf("a double-spaced key was not taken whole:\n%s", masked)
	}
}

func TestScanSecretsThirdPassEdges(t *testing.T) {
	for _, text := range []string{
		"postgres://admin:2024-Winter!x@db/app",
		"redis://:12345@cache",
	} {
		if len(scanSecrets(text)) == 0 {
			t.Errorf("a password that starts with digits was let through: %q", text)
		}
	}
	bang := "https://x.example/login?password=Summer2024!"
	if out := maskedText(bang, scanSecrets(bang)); strings.Contains(out, "!") {
		t.Errorf("the last character of a password was printed:\n%s", out)
	}
	if hits := scanSecrets("/cb?auth=OAuth2Bearer&x=1"); len(hits) > 0 {
		t.Errorf("an auth method name was flagged: %+v", hits)
	}
}
