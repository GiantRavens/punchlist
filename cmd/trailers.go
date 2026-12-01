package cmd

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"punchlist/task"

	"github.com/spf13/cobra"
)

// Commits and tickets (pin #62). Once numbers are local, a number typed in a
// commit message means nothing to the next person, so the repo speaks in
// keys:
//
//	Pin: k7f3qa          this commit is work on that ticket
//	Closes-Pin: k7f3qa   and it finishes it
//
// Three pieces. A commit-msg hook rewrites a number in either trailer to the
// ticket's key before the commit is recorded, and stops the commit when the
// number names no ticket. `pin log REF` lists the commits that cite a ticket.
// And when a commit with Closes-Pin arrives on the default branch (a merge, a
// pull, a commit made there), the ticket moves to DONE with the commit in its
// log. That last step changes a ticket file; like every other pin write it is
// left in the working tree for a person to commit.

var (
	// a trailer may be indented: git indents the messages it gathers into a
	// squash commit
	trailerLine  = regexp.MustCompile(`(?i)^([ \t]*)(closes-pin|pin):[ \t]*(.*?)[ \t\r]*$`)
	trailerSplit = regexp.MustCompile(`[,\s]+`)
	numberToken  = regexp.MustCompile(`^#?([0-9]{1,9})$`)
	scissorsLine = "# ------------------------ >8 ------------------------"
)

// trailerRef is one ticket named in a trailer.
type trailerRef struct {
	Token  string // a key, or a number without its '#'
	Closes bool
}

// trailerTokens reads the value of a would-be trailer. It is a trailer only
// if every word in it could name a ticket: a number, or something shaped
// like a key. "Pin: 2 of the 3 issues" is a sentence, and is left alone.
func trailerTokens(value string) (tokens []string, ok bool) {
	for _, tok := range trailerSplit.Split(strings.TrimSpace(value), -1) {
		tok = strings.TrimRight(tok, ".;:") // "Closes-Pin: k7f3qa." at the end of a line
		if tok == "" {
			continue
		}
		if m := numberToken.FindStringSubmatch(tok); m != nil {
			tokens = append(tokens, tok)
			continue
		}
		low := strings.ToLower(tok)
		if len(low) < keyLength || !isKeyShaped(low) {
			return nil, false
		}
		tokens = append(tokens, tok)
	}
	return tokens, len(tokens) > 0
}

// trailerLinesOf walks the lines of a commit message that are ticket
// trailers: never the subject, nothing below the scissors line. draft is
// true for a message still being written (the commit-msg hook), where lines
// starting with '#' are git's comments and not yet stripped; in a recorded
// message every line is the author's.
func trailerLinesOf(msg string, draft bool, visit func(i int, indent, label string, tokens []string)) []string {
	lines := strings.Split(msg, "\n")
	subject := true
	for i, line := range lines {
		if draft && strings.TrimRight(line, "\r") == scissorsLine {
			break
		}
		if subject {
			if strings.TrimSpace(line) != "" && !(draft && strings.HasPrefix(line, "#")) {
				subject = false // the first real line is the subject, whatever it says
			}
			continue
		}
		m := trailerLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if tokens, ok := trailerTokens(m[3]); ok {
			visit(i, m[1], m[2], tokens)
		}
	}
	return lines
}

// parseTrailers lists the tickets a recorded commit message cites.
func parseTrailers(msg string) []trailerRef {
	return collectTrailers(msg, false)
}

// draftTrailers lists the tickets a message still being written cites, on
// the lines the author typed at the margin.
func draftTrailers(msg string) []trailerRef {
	return collectTrailers(msg, true)
}

func collectTrailers(msg string, draft bool) []trailerRef {
	var refs []trailerRef
	trailerLinesOf(msg, draft, func(_ int, indent, label string, tokens []string) {
		if draft && indent != "" {
			return
		}
		for _, tok := range tokens {
			refs = append(refs, trailerRef{Token: strings.ToLower(strings.TrimPrefix(tok, "#")), Closes: strings.EqualFold(label, "closes-pin")})
		}
	})
	return refs
}

// rewriteTrailers replaces each number in a Pin: or Closes-Pin: trailer with
// what resolve gives for it (the ticket's key; the number itself where the
// scope's numbers are shared and the ticket has no key). Anything that is
// not a number is left as written. An error from resolve stops the rewrite.
func rewriteTrailers(msg string, resolve func(n int) (string, error)) (out string, changes []string, err error) {
	lines := strings.Split(msg, "\n")
	trailerLinesOf(msg, true, func(i int, indent, label string, tokens []string) {
		// An indented line is quoted text (a config snippet, a pasted
		// message), not something the author is saying about this commit.
		// Recorded messages are read more generously, because git indents
		// the trailers it gathers into a squash commit.
		if err != nil || indent != "" {
			return
		}
		var rewritten []string
		changed := false
		for _, tok := range tokens {
			m := numberToken.FindStringSubmatch(tok)
			if m == nil {
				rewritten = append(rewritten, tok)
				continue
			}
			n, _ := strconv.Atoi(m[1])
			key, rerr := resolve(n)
			if rerr != nil {
				err = fmt.Errorf("%s: %s: %w", label, tok, rerr)
				return
			}
			if key != strconv.Itoa(n) {
				changes = append(changes, fmt.Sprintf("%s -> %s", tok, key))
				changed = true
			}
			rewritten = append(rewritten, key)
		}
		if changed {
			ending := ""
			if strings.HasSuffix(lines[i], "\r") {
				ending = "\r"
			}
			lines[i] = indent + label + ": " + strings.Join(rewritten, ", ") + ending
		}
	})
	if err != nil {
		return "", nil, err
	}
	return strings.Join(lines, "\n"), changes, nil
}

// repoScopes finds the pin scopes in a work tree: every folder that holds a
// .punchlist directory. Tracked ones are found through git at any depth; a
// short walk finds the ones git does not track (a scope may ignore its own
// .punchlist), and the scope the command was run from is always included.
func repoScopes(top string) []string {
	found := map[string]bool{}
	if out, err := git(top, "ls-files", "-z", "--", ":(glob)**/.punchlist/*", ".punchlist/*"); err == nil {
		for _, p := range strings.Split(out, "\x00") {
			if i := strings.Index("/"+p, "/.punchlist/"); p != "" && i >= 0 {
				found[filepath.Join(top, filepath.FromSlash(strings.TrimSuffix(("/" + p)[:i], "/")))] = true
			}
		}
	}
	_ = filepath.WalkDir(top, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(top, path)
		if rel != "." {
			name := d.Name()
			if strings.HasPrefix(name, ".") || name == "node_modules" {
				return filepath.SkipDir
			}
			if strings.Count(filepath.ToSlash(rel), "/") >= 3 {
				return filepath.SkipDir
			}
		}
		if info, statErr := os.Stat(filepath.Join(path, ".punchlist")); statErr == nil && info.IsDir() {
			found[path] = true
		}
		return nil
	})
	for _, start := range []string{os.Getenv("GIT_PREFIX"), "."} {
		if start == "" {
			continue
		}
		dir := start
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(top, dir)
		}
		if start == "." {
			dir, _ = os.Getwd()
		}
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			dir = resolved // git reports the work tree with symlinks resolved
		}
		for d := filepath.Clean(dir); strings.HasPrefix(d, filepath.Clean(top)); d = filepath.Dir(d) {
			if info, statErr := os.Stat(filepath.Join(d, ".punchlist")); statErr == nil && info.IsDir() {
				found[d] = true
				break
			}
			if d == filepath.Dir(d) {
				break
			}
		}
	}
	scopes := make([]string, 0, len(found))
	for s := range found {
		scopes = append(scopes, filepath.Clean(s))
	}
	sort.Strings(scopes)
	return scopes
}

// scopeHolding is the deepest scope whose folder contains path (relative to
// the work tree), or "".
func scopeHolding(top string, scopes []string, path string) string {
	abs := filepath.Join(top, filepath.FromSlash(path))
	best := ""
	for _, s := range scopes {
		if abs == s || strings.HasPrefix(abs, s+string(filepath.Separator)) {
			if len(s) > len(best) {
				best = s
			}
		}
	}
	return best
}

// commitScopes lists the scopes a commit's changes fall in.
func commitScopes(top string, scopes []string, hash string) map[string]bool {
	touched := map[string]bool{}
	out, err := git(top, "show", "--name-only", "--format=", "-z", "-m", "--first-parent", hash)
	if err != nil {
		return touched
	}
	for _, p := range strings.Split(out, "\x00") {
		if p = strings.TrimSpace(p); p != "" {
			if s := scopeHolding(top, scopes, p); s != "" {
				touched[s] = true
			}
		}
	}
	return touched
}

// inScope runs fn with the scope at root as the current one. Every pin
// lookup starts from the working directory, and a hook runs at the top of
// the work tree, which need not be where the scope is.
func inScope(root string, fn func() error) error {
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	if err := os.Chdir(root); err != nil {
		return err
	}
	resetKeyScanCache()
	resetIndexCache()
	defer func() {
		_ = os.Chdir(wd)
		resetKeyScanCache()
		resetIndexCache()
	}()
	return fn()
}

// scopeForCommit decides which scope a number in a commit message belongs
// to: the one scope the commit's files fall in; else the scope the commit
// was made from; else the only scope there is. Where none of those settles
// it the commit is stopped: a guess would record another ticket's key.
func scopeForCommit(top string) (string, error) {
	scopes := repoScopes(top)
	if len(scopes) == 0 {
		return "", fmt.Errorf("this repository has no pin scope to look the number up in")
	}
	touched := map[string]bool{}
	if staged, err := stagedChangedPaths(top); err == nil {
		for _, p := range staged {
			if s := scopeHolding(top, scopes, p); s != "" {
				touched[s] = true
			}
		}
	}
	if len(touched) == 1 {
		for s := range touched {
			return s, nil
		}
	}
	if prefix := os.Getenv("GIT_PREFIX"); prefix != "" {
		if s := scopeHolding(top, scopes, filepath.ToSlash(filepath.Join(prefix, "x"))); s != "" {
			return s, nil
		}
	}
	if len(scopes) == 1 {
		return scopes[0], nil
	}
	return "", fmt.Errorf("this repository has %d pin scopes and the commit does not say which one a number means; write the ticket's key instead", len(scopes))
}

// keyForNumber gives what a trailer should say for a number in the current
// scope: the ticket's key, or the number itself where the ticket has no key
// and the scope's numbers are shared (then the number does mean the same
// thing to everyone).
func keyForNumber(n int) (string, error) {
	path, err := findTaskFile(n)
	if err != nil {
		return "", fmt.Errorf("no ticket %d here (%v)", n, err)
	}
	t, err := loadTask(path)
	if err != nil {
		return "", err
	}
	if t.Key != "" {
		return strings.ToLower(t.Key), nil
	}
	if t.LocalNumber {
		return "", fmt.Errorf("ticket %d has no key", n)
	}
	return strconv.Itoa(n), nil
}

// newTrailersCmd is the commit-msg hook: `pin trailers FILE`.
func newTrailersCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "trailers FILE",
		Short:  "Rewrite ticket numbers in a commit message's Pin: trailers to keys (the commit-msg hook)",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			raw, err := os.ReadFile(args[0])
			if err != nil {
				failf("pin: cannot read the commit message: %v\n", err)
				return
			}
			needs := false
			for _, ref := range draftTrailers(string(raw)) {
				if numberToken.MatchString(ref.Token) {
					needs = true
				}
			}
			if !needs {
				return // no number to rewrite: most commits
			}
			cwd, _ := os.Getwd()
			top, err := gitTopLevel(cwd)
			if err != nil {
				failf("pin: %v\n", err)
				return
			}
			scope, err := scopeForCommit(top)
			if err != nil {
				failf("pin: the commit was stopped: %v\n", err)
				return
			}
			var out string
			var changes []string
			err = inScope(scope, func() error {
				var rerr error
				out, changes, rerr = rewriteTrailers(string(raw), keyForNumber)
				return rerr
			})
			if err != nil {
				failf("pin: the commit was stopped: %v\n     A Pin: or Closes-Pin: trailer names a ticket by number or key. Fix the message and commit again.\n", err)
				return
			}
			if out == string(raw) {
				return
			}
			if err := os.WriteFile(args[0], []byte(out), 0644); err != nil {
				failf("pin: cannot write the commit message: %v\n", err)
				return
			}
			fmt.Fprintf(os.Stderr, "pin: trailer rewritten to the ticket's key (%s); a number is this checkout's own\n", strings.Join(changes, ", "))
		},
	}
}

// citingCommit is one commit that cites a ticket.
type citingCommit struct {
	Hash    string `json:"hash"`
	Date    string `json:"date"`
	Subject string `json:"subject"`
	Closes  bool   `json:"closes"`
}

// recordSep ends one commit in pin's `git log` output. A commit message
// cannot hold a NUL, so the fields are NUL-separated; the record separator
// is long enough not to turn up in a message by accident.
const recordSep = "\x1e\x1dpin-record\x1d\x1e"

// commitRecord is one commit as pin reads it.
type commitRecord struct {
	Hash, Date, Subject, Body string
	Authored                  string // author time, which a rebase or reword keeps
}

// readCommits runs `git log` over a range and returns the commits, newest
// first. Trailers are read in Go, not with --grep: grep would make "-1" mean
// "the newest commit that matches" instead of "the newest commit".
func readCommits(top string, rangeArgs ...string) ([]commitRecord, error) {
	args := append([]string{"log", "--format=%H%x00%ad%x00%s%x00%aI%x00%B" + recordSep, "--date=short"}, rangeArgs...)
	out, err := git(top, args...)
	if err != nil {
		if strings.Contains(err.Error(), "does not have any commits") {
			return nil, nil
		}
		return nil, err
	}
	var commits []commitRecord
	for _, rec := range strings.Split(out, recordSep) {
		fields := strings.SplitN(strings.TrimLeft(rec, "\n"), "\x00", 5)
		if len(fields) == 5 {
			commits = append(commits, commitRecord{Hash: fields[0], Date: fields[1], Subject: fields[2], Authored: fields[3], Body: fields[4]})
		}
	}
	return commits, nil
}

// commitsCiting lists the commits whose trailers name the ticket, newest
// first. keys match anywhere; numbers match only in commits that touch this
// scope when the repository has more than one, because another scope's
// ticket 1 is a different ticket. all widens the search to every ref.
func commitsCiting(top, scope string, keys, numbers []string, all bool) ([]citingCommit, error) {
	wantKey, wantNum := map[string]bool{}, map[string]bool{}
	for _, k := range keys {
		wantKey[strings.ToLower(k)] = true
	}
	for _, n := range numbers {
		wantNum[n] = true
	}
	var rangeArgs []string
	if all {
		rangeArgs = append(rangeArgs, "--all")
	}
	records, err := readCommits(top, append([]string{"-i", "-E", "--grep=^[ \t]*(closes-)?pin:"}, rangeArgs...)...)
	if err != nil {
		return nil, err
	}
	scopes := repoScopes(top)
	var commits []citingCommit
	for _, rec := range records {
		cited, closes := false, false
		for _, ref := range parseTrailers(rec.Body) {
			match := wantKey[ref.Token]
			if !match && wantNum[ref.Token] {
				match = len(scopes) <= 1 || commitScopes(top, scopes, rec.Hash)[filepath.Clean(scope)]
			}
			if match {
				cited = true
				closes = closes || ref.Closes
			}
		}
		if cited {
			commits = append(commits, citingCommit{Hash: rec.Hash[:shortHashLen], Date: rec.Date, Subject: rec.Subject, Closes: closes})
		}
	}
	return commits, nil
}

// shortHashLen is how much of a commit hash pin prints and records. It is
// fixed, not git's abbreviation, which grows with the repository: a ticket's
// log must name the same commit the same way later.
const shortHashLen = 12

func newLogCmd() *cobra.Command {
	var all, jsonOut bool
	cmd := &cobra.Command{
		Use:   "log ID",
		Short: "List the commits that cite a ticket in a Pin: or Closes-Pin: trailer",
		Long: "Lists the commits on the current branch (or, with --all, on every branch) whose message has a\n" +
			"`Pin:` or `Closes-Pin:` trailer naming the ticket, newest first.\n\n" +
			"  Pin: k7f3qa          this commit is work on that ticket\n" +
			"  Closes-Pin: k7f3qa   and it finishes it\n\n" +
			"Write the key, or a number: with `pin hooks install`, a number in either trailer is rewritten to\n" +
			"the ticket's key before the commit is recorded, and a number that names no ticket stops the\n" +
			"commit. When a commit with Closes-Pin arrives on the default branch, the ticket moves to DONE\n" +
			"with the commit in its log (`pin close-merged` does the same by hand).\n\n" +
			"A ticket that had a shared number before its scope moved to keys is also found by that number,\n" +
			"so commits older than the migration still show.",
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			ids, err := parseTaskIDs(args)
			if err != nil {
				failf("Invalid task ID: %v\n", err)
				return
			}
			path, err := findTaskFile(ids[0])
			if err != nil {
				if printNotPunchlistError(err) {
					return
				}
				failf("Error finding task: %v\n", err)
				return
			}
			t, err := loadTask(path)
			if err != nil {
				failf("Error: %v\n", err)
				return
			}
			var keys, numbers []string
			if t.Key != "" {
				keys = append(keys, strings.ToLower(t.Key))
			}
			if t.LegacyID > 0 {
				numbers = append(numbers, strconv.Itoa(t.LegacyID))
			}
			if !t.LocalNumber {
				numbers = append(numbers, strconv.Itoa(t.ID))
			}
			tokens := append(append([]string(nil), keys...), numbers...)
			top, err := gitTopLevel(filepath.Dir(path))
			if err != nil {
				failf("Error: %v\n", err)
				return
			}
			commits, err := commitsCiting(top, mustRoot(), keys, numbers, all)
			if err != nil {
				failf("Error: %v\n", err)
				return
			}
			if jsonOut {
				if commits == nil {
					commits = []citingCommit{}
				}
				out, _ := json.MarshalIndent(commits, "", "  ")
				fmt.Println(string(out))
				return
			}
			if len(commits) == 0 {
				fmt.Printf("No commit cites task %d (%s).\n", t.ID, strings.Join(tokens, ", "))
				return
			}
			for _, c := range commits {
				mark := ""
				if c.Closes {
					mark = "  (closes)"
				}
				fmt.Printf("%s  %s  %s%s\n", c.Hash, c.Date, stripControl(c.Subject), mark)
			}
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "search every branch, not only the current one")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "emit the commits as JSON")
	return cmd
}

// defaultBranchName is the branch that is the truth for this repo: the one
// origin's HEAD points at; else the one git is configured to start a repo
// with, a main or a master, if it exists here; else, where there is no
// remote at all, the only branch there is. "" when none of those settles it.
func defaultBranchName(top string) string {
	if out, err := git(top, "symbolic-ref", "-q", "--short", "refs/remotes/origin/HEAD"); err == nil && out != "" {
		return strings.TrimPrefix(strings.TrimSpace(out), "origin/")
	}
	candidates := []string{}
	if out, err := git(top, "config", "--get", "init.defaultBranch"); err == nil && strings.TrimSpace(out) != "" {
		candidates = append(candidates, strings.TrimSpace(out))
	}
	candidates = append(candidates, "main", "master")
	for _, name := range candidates {
		if _, err := git(top, "rev-parse", "-q", "--verify", "refs/heads/"+name); err == nil {
			return name
		}
	}
	// A repository with no remote and one branch has only that branch to be
	// the truth. With a remote the answer is the remote's to give: a
	// single-branch clone of a feature branch has one local branch too.
	if remotes, err := git(top, "remote"); err == nil && strings.TrimSpace(remotes) == "" {
		if out, err := git(top, "for-each-ref", "--format=%(refname:short)", "refs/heads"); err == nil {
			if branches := strings.Fields(out); len(branches) == 1 {
				return branches[0]
			}
		}
	}
	return ""
}

// closeCited moves the ticket a Closes-Pin token names to DONE, in the
// current scope. found is false when the token names no ticket here.
//
// The ticket's log records the commit, by a fixed-length hash and by its
// author time. That record is what makes a closing happen once: a ticket
// someone reopened is not closed again by the same commit, even after the
// commit was given a new hash by a rebase (the author time survives that),
// and even when the ticket was already DONE when the commit arrived.
func closeCited(token string, rec commitRecord) (found bool, message string, err error) {
	var id int
	if numberToken.MatchString(token) {
		if localNumbersOn(mustRoot()) {
			return false, "", nil // a number in a commit means nothing where numbers are local
		}
		id, _ = strconv.Atoi(token)
	} else {
		exact, _ := keyMatches(strings.ToLower(token))
		if len(exact) != 1 {
			return false, "", nil
		}
		if id, err = numberOfKeyed(exact[0]); err != nil {
			return false, "", nil
		}
	}
	path, err := findTaskFile(id)
	if err != nil {
		return false, "", nil
	}
	t, err := loadTask(path)
	if err != nil {
		return true, "", err
	}
	hash := rec.Hash[:shortHashLen]
	seen := strings.Contains(t.Body, "Closed by commit "+rec.Hash[:7])
	if rec.Authored != "" && strings.Contains(t.Body, "(Closes-Pin, authored "+rec.Authored+")") {
		seen = true
	}
	if seen {
		return true, "", nil // this commit was already acted on; whatever was done since stands
	}
	note := fmt.Sprintf("Closed by commit %s (Closes-Pin, authored %s)", hash, rec.Authored)
	rel := path
	if top, topErr := gitTopLevel(filepath.Dir(path)); topErr == nil {
		if r, relErr := filepath.Rel(top, path); relErr == nil {
			rel = r
		}
	}
	if t.State == task.StateDone {
		// nothing to change, but the commit is recorded: reopening the
		// ticket later must not make this commit close it
		at := t.UpdatedAt
		addLog(t, note)
		t.UpdatedAt = at
		if err := t.Write(path); err != nil {
			return true, "", err
		}
		return true, fmt.Sprintf("Task %d (%s) was already DONE; commit %s is noted in its log: %s", t.ID, token, hash, rel), nil
	}
	old := t.State
	changeState(t, task.StateDone)
	addLog(t, fmt.Sprintf("State changed from %s to %s", old, task.StateDone))
	addLog(t, note)
	if err := t.Write(path); err != nil {
		return true, "", err
	}
	return true, fmt.Sprintf("Task %d (%s) closed by commit %s: %s", t.ID, token, hash, rel), nil
}

func mustRoot() string {
	root, _ := punchlistRoot()
	return root
}

func newCloseMergedCmd() *cobra.Command {
	var hook bool
	var rewrite string
	cmd := &cobra.Command{
		Use:   "close-merged [REVISION-RANGE]",
		Short: "Close the tickets that commits on the default branch finish (Closes-Pin)",
		Long: "Looks at commits on the default branch for `Closes-Pin:` trailers and moves each ticket named to\n" +
			"DONE, with the commit in its log. `pin hooks install` runs this after a merge, a pull or a commit\n" +
			"on the default branch; by hand it takes a revision range (default: the last 100 commits).\n\n" +
			"It does nothing on any other branch: a branch is a proposal, and a ticket closes when the work\n" +
			"lands. A ticket already DONE, or one this commit closed before and someone reopened, is left\n" +
			"alone. The ticket change is left in the working tree for you to commit; pin never commits.",
		Args: cobra.MaximumNArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			cwd, _ := os.Getwd()
			top, err := gitTopLevel(cwd)
			if err != nil {
				if !hook {
					failf("Error: %v\n", err)
				}
				return
			}
			current, _ := git(top, "symbolic-ref", "-q", "--short", "HEAD")
			def := defaultBranchName(top)
			if def == "" || strings.TrimSpace(current) != def {
				if !hook && def == "" {
					fmt.Println("Cannot tell which branch is the default one here: origin's HEAD is not set, and there is no main or master.")
					fmt.Println("Tickets close when the work lands on the default branch. If origin has one: git remote set-head origin -a")
				} else if !hook {
					fmt.Printf("Not on the default branch (%s): tickets close when the work lands there.\n", def)
				}
				return
			}
			// which commits are new here
			hasRev := func(rev string) bool {
				_, err := git(top, "rev-parse", "-q", "--verify", rev+"^{commit}")
				return err == nil
			}
			lastCommit := []string{"-1", "HEAD"}
			if hasRev("HEAD^1") {
				// the commit just made, and everything it brought with it
				// when it is a merge
				lastCommit = []string{"HEAD^1..HEAD"}
			}
			rangeArgs := []string{"-100", "HEAD"}
			switch {
			case len(args) == 1:
				if strings.HasPrefix(args[0], "-") {
					failf("Give a revision range, such as main~20..main\n")
					return
				}
				rangeArgs = []string{args[0]}
			case hook && (os.Getenv("PIN_HOOK") == "post-merge" || rewrite == "rebase"):
				// a merge, a pull or a rebase moved the branch from ORIG_HEAD
				rangeArgs = lastCommit
				if hasRev("ORIG_HEAD") {
					rangeArgs = []string{"ORIG_HEAD..HEAD"}
				}
			case hook:
				rangeArgs = lastCommit
			}
			records, err := readCommits(top, rangeArgs...)
			if err != nil {
				if !hook {
					failf("Error: %v\n", err)
				}
				return
			}
			scopes := repoScopes(top)
			closed := 0
			// oldest first, so the log reads in the order things happened
			for i := len(records) - 1; i >= 0; i-- {
				rec := records[i]
				var touched map[string]bool
				for _, ref := range parseTrailers(rec.Body) {
					if !ref.Closes {
						continue
					}
					candidates := scopes
					if numberToken.MatchString(ref.Token) && len(scopes) > 1 {
						// a number means a ticket only within a scope: the
						// one this commit's files are in, and no other
						if touched == nil {
							touched = commitScopes(top, scopes, rec.Hash)
						}
						candidates = nil
						if len(touched) == 1 {
							for s := range touched {
								candidates = []string{s}
							}
						}
					}
					for _, scope := range candidates {
						var found bool
						var message string
						err := inScope(scope, func() error {
							return withProjectWriteLock(scope, func() error {
								var cerr error
								found, message, cerr = closeCited(ref.Token, rec)
								return cerr
							})
						})
						if err != nil {
							fmt.Fprintf(os.Stderr, "pin: could not close %s (cited by %s): %v\n", ref.Token, rec.Hash[:shortHashLen], err)
						}
						if message != "" {
							fmt.Println(message)
							closed++
						}
						if found {
							break
						}
					}
				}
			}
			if closed > 0 {
				fmt.Printf("%d ticket(s) updated. The change is in your working tree: commit it.\n", closed)
			} else if !hook {
				fmt.Println("No ticket to close.")
			}
		},
	}
	cmd.Flags().BoolVar(&hook, "hook", false, "run quietly, as a git hook does")
	cmd.Flags().StringVar(&rewrite, "rewrite", "", "with --hook: what git's post-rewrite hook was called for (rebase, amend)")
	_ = cmd.Flags().MarkHidden("rewrite")
	return cmd
}
