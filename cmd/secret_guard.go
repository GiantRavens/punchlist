package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"punchlist/task"
)

// The credential scan at write time (pin #68). `pin share` and the commit
// guard catch a credential late: by then it is in the file, and one typed
// into a title is in the file name too. Here the scan runs as the text is
// written, so the person hears about it while the fix is still "type it
// again without the token".
//
// A private ticket, or any ticket in a scope that does not share, is
// written with a warning: what its owner keeps on their own machine is
// theirs to choose. A ticket that travels with the repo is refused.

// newSecretHits gives the findings in a ticket as it is about to be written
// that the file on disk does not already hold and scan_allow does not cover.
// What was already there is `pin doctor`'s to report; a later state change
// must not be blocked by it.
func newSecretHits(t *task.Task, path string) []secretHit {
	out, err := t.Render()
	if err != nil {
		return nil
	}
	hits := unallowedHits(scanSecrets(string(out)), t.ScanAllow)
	if len(hits) == 0 {
		return nil
	}
	old, err := os.ReadFile(path)
	if err != nil {
		return hits // a new file: everything in it is new
	}
	had := map[string]bool{}
	for _, h := range scanSecrets(string(old)) {
		had[h.Fingerprint] = true
	}
	var fresh []secretHit
	for _, h := range hits {
		if !had[h.Fingerprint] {
			fresh = append(fresh, h)
		}
	}
	return fresh
}

// travels reports whether a ticket at path goes out with the repo: a sharing
// scope, and not under tasks/private.
func travels(path string) bool {
	root, err := punchlistRoot()
	if err != nil {
		return false
	}
	if _, sharing := sharingScope(root); !sharing {
		return false
	}
	return !isPrivatePath(root, path)
}

// gitWouldCarry reports a path inside a git work tree that no ignore rule
// covers. A scope that does not share has no private folder, so its tickets
// are written with a warning; where git tracks them, the warning says so.
func gitWouldCarry(path string) bool {
	dir := filepath.Dir(path)
	for {
		if _, err := os.Stat(dir); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
	if _, err := gitTopLevel(dir); err != nil {
		return false
	}
	_, err := git(dir, "check-ignore", "-q", "--no-index", "--", path)
	return err != nil // exit 1: not ignored
}

const secretDoctrine = "A ticket is no place for a credential: name where it lives (a vault entry, an env var) instead of pasting it."

// secretVerdict judges a ticket about to be written to path. An error means
// do not write; a non-empty warning is for stderr, and the write goes ahead.
// Neither ever holds the matched text. creating words the way out for a
// ticket that does not exist yet.
func secretVerdict(t *task.Task, path string, creating bool) (warning string, err error) {
	hits := newSecretHits(t, path)
	if len(hits) == 0 {
		return "", nil
	}
	what := describeHits(hits)
	if travels(path) {
		way := fmt.Sprintf("If the scan is wrong: `pin private %d`, make the change there, then `pin share %d --allow-flagged`.", t.ID, t.ID)
		if creating {
			way = "If the scan is wrong: create it with --private, then `pin share <id> --allow-flagged`."
		}
		return "", fmt.Errorf("not written: %s, and this ticket travels with the repo. %s %s", what, secretDoctrine, way)
	}
	rendered, _ := t.Render()
	msg := fmt.Sprintf("Warning: %s. %s Written anyway", what, secretDoctrine)
	if root, rootErr := punchlistRoot(); rootErr == nil {
		if _, sharing := sharingScope(root); sharing {
			msg += ": this ticket is private. `pin share` will refuse it as it stands"
		}
	}
	msg += "."
	if titleHit(string(rendered), hits) {
		msg += " The title holds it; the file name leaves it out."
	}
	if gitWouldCarry(path) {
		msg += " git does not ignore this file: it goes out with the next commit that adds it."
	}
	return msg, nil
}

// writeTaskChecked is t.Write for the commands that put typed text into a
// ticket: it refuses or warns per secretVerdict, then writes.
func writeTaskChecked(t *task.Task, path string) error {
	warning, err := secretVerdict(t, path, false)
	if err != nil {
		return err
	}
	if warning != "" {
		fmt.Fprintln(os.Stderr, warning)
	}
	return t.Write(path)
}

// warnSecretsInText warns about text that goes somewhere other than a ticket
// file (a private note). what names it: "the private note".
func warnSecretsInText(what, text string) {
	hits := scanSecrets(text)
	if len(hits) == 0 {
		return
	}
	var kinds []string
	seen := map[string]bool{}
	for _, g := range groupHits(hits) {
		if !seen[g.Label] {
			seen[g.Label] = true
			kinds = append(kinds, withArticle(g.Label))
		}
	}
	fmt.Fprintf(os.Stderr, "Warning: %s looks like it holds %s. %s Written anyway: it stays on this machine.\n",
		what, strings.Join(kinds, " and "), secretDoctrine)
}

// warnSecretsInFile is for `pin edit`, where the editor has already written:
// all that is left is to say so. before is the file as it was.
func warnSecretsInFile(path string, before []byte) {
	after, err := os.ReadFile(path)
	if err != nil {
		return
	}
	had := map[string]bool{}
	for _, h := range scanSecrets(string(before)) {
		had[h.Fingerprint] = true
	}
	allowed := readBlobIdentity(string(after)).ScanAllow
	var fresh []secretHit
	for _, h := range unallowedHits(scanSecrets(string(after)), allowed) {
		if !had[h.Fingerprint] {
			fresh = append(fresh, h)
		}
	}
	if len(fresh) == 0 {
		return
	}
	msg := fmt.Sprintf("Warning: %s. %s", describeHits(fresh), secretDoctrine)
	if travels(path) {
		msg += " This ticket travels with the repo: take it out before you commit (the commit guard will refuse it)."
	}
	fmt.Fprintln(os.Stderr, msg)
}
