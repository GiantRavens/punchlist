package cmd

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"punchlist/task"

	"github.com/spf13/cobra"
)

// Privacy by location (pin #57). In a sharing scope a ticket lives in exactly
// one place: tasks/ travels with the repo, tasks/private/ is git-ignored.
// Sharing a ticket is a move, never a copy, so there is no second version to
// keep in step and no publication step to get wrong.

// ignoreLines are what `pin share --init` adds to the scope's .gitignore.
// The trash is on the list because a deleted private ticket lands there, and
// the lock because a commit made mid-mutation could otherwise pick it up.
var ignoreLines = []string{
	"/tasks/" + privateDirName + "/",
	"/.punchlist/" + localDirName + "/",
	"/.punchlist/write.lock*",
	"/.trash/",
}

// privateTasksDir is the scope's private folder.
func privateTasksDir(root string) string {
	return filepath.Join(root, "tasks", privateDirName)
}

// isPrivatePath reports whether a task file sits under tasks/private/.
func isPrivatePath(root, path string) bool {
	rel, err := filepath.Rel(filepath.Join(root, "tasks"), path)
	if err != nil {
		return false
	}
	// any casing counts: on a case-insensitive disk tasks/Private IS
	// tasks/private, and git records whichever spelling was typed
	first := strings.SplitN(filepath.ToSlash(rel), "/", 2)[0]
	return strings.EqualFold(first, privateDirName)
}

// privateTwins finds the tickets that are in two places in a sharing scope:
// one copy under tasks/ and one under tasks/private/ (pin #72). That is what
// a checkout leaves when a ticket was made private on another branch: git
// puts the tracked copy back beside the ignored one. The map is shared copy
// to private copy.
//
// Identity decides, not the file name: the two files hold the same key (a
// retitle renames a private ticket's file), or, for an old ticket without a
// key, the same number under the same name. Exactly two files, one on each
// side of the private line. Anything else that shares a key or a number is
// the duplicate it always was, and stays an error. A scope that does not
// share has no private side, so nothing there is a twin.
func privateTwins(root string) map[string]string {
	root = filepath.Clean(root)
	if m, ok := twinCache[root]; ok {
		return m
	}
	m := map[string]string{}
	twinCache[root] = m
	if _, sharing := sharingScope(root); !sharing {
		return m
	}
	groups := map[string][]string{}
	for _, f := range listTaskFiles(root) {
		key, id, _, ok := readIdentity(f)
		if !ok {
			continue // no frontmatter, or neither a key nor a number: not a ticket
		}
		group := "key:" + key
		if !validKey(key) {
			group = fmt.Sprintf("number:%d:%s", id, filepath.Base(f))
		}
		groups[group] = append(groups[group], f)
	}
	for _, files := range groups {
		if len(files) != 2 {
			continue
		}
		a, b := isPrivatePath(root, files[0]), isPrivatePath(root, files[1])
		switch {
		case a && !b:
			m[files[1]] = files[0]
		case b && !a:
			m[files[0]] = files[1]
		}
	}
	return m
}

var twinCache = map[string]map[string]string{}

// privateTwin picks the private copy when paths are the two copies of one
// ticket. The private copy is the one to use: it is the person's later
// decision on this machine, and nothing written to it travels.
func privateTwin(root string, paths []string) (private string, ok bool) {
	if len(paths) != 2 {
		return "", false
	}
	twins := privateTwins(root)
	for i, shared := range paths {
		if p, found := twins[shared]; found && p == paths[1-i] {
			noteTwin(root, shared)
			return p, true
		}
	}
	return "", false
}

// shadowedByPrivate reports the leftover shared copy of a ticket that is
// also private here. Lists leave it out, so the ticket shows once; `pin
// doctor` is where it is reported.
func shadowedByPrivate(tasksPath, path string) bool {
	root := filepath.Dir(filepath.Clean(tasksPath))
	if _, ok := privateTwins(root)[path]; ok {
		noteTwin(root, path)
		return true
	}
	return false
}

var twinNoted = map[string]bool{}

// noteTwin says once per run, on stderr, that a ticket is in two places.
func noteTwin(root, shared string) {
	if twinNoted[shared] {
		return
	}
	twinNoted[shared] = true
	rel, err := filepath.Rel(root, shared)
	if err != nil {
		rel = shared
	}
	fmt.Fprintf(os.Stderr, "Note: %s is tracked on this branch, and the same ticket is also under tasks/private/ here; pin is using the private copy. `pin doctor` says how to settle it.\n", filepath.ToSlash(rel))
}

// visibilityOf names where a task file lives.
func visibilityOf(root, path string) string {
	if isPrivatePath(root, path) {
		return visibilityPrivate
	}
	return visibilityShared
}

// counterpartPath maps a task file to the same relative place on the other
// side: tasks/sub/x.md <-> tasks/private/sub/x.md.
func counterpartPath(root, path string, toPrivate bool) (string, error) {
	tasksPath := filepath.Join(root, "tasks")
	rel, err := filepath.Rel(tasksPath, path)
	if err != nil {
		return "", err
	}
	if toPrivate {
		return filepath.Join(tasksPath, privateDirName, rel), nil
	}
	slashed := filepath.ToSlash(rel)
	if i := strings.IndexByte(slashed, '/'); i >= 0 && strings.EqualFold(slashed[:i], privateDirName) {
		slashed = slashed[i+1:]
	}
	return filepath.Join(tasksPath, filepath.FromSlash(slashed)), nil
}

// sharingScope loads the settings of a scope and reports whether it shares.
func sharingScope(root string) (collabSettings, bool) {
	c, err := loadCollab(root)
	if err != nil {
		return c, false
	}
	return c, c.Sharing
}

// newTaskVisibility decides where a ticket being created goes. An explicit
// flag wins; otherwise a sharing scope uses its default, which is private
// unless the scope says shared. A scope that does not share has no private
// folder, so asking for one there is an error, not a silent flat file.
func newTaskVisibility(root string, flags createFlags) (string, error) {
	if flags.private && flags.shared {
		return "", fmt.Errorf("--private and --shared cannot both be given")
	}
	c, sharing := sharingScope(root)
	if flags.private {
		if !sharing {
			return "", fmt.Errorf("--private needs a sharing scope; run `pin share --init` first")
		}
		return visibilityPrivate, nil
	}
	if flags.shared || !sharing {
		return visibilityShared, nil
	}
	if c.DefaultVisibility == visibilityShared {
		return visibilityShared, nil
	}
	return visibilityPrivate, nil
}

// listTaskFiles returns every task file under tasks/, private ones included.
func listTaskFiles(root string) []string {
	var files []string
	_ = filepath.WalkDir(filepath.Join(root, "tasks"), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(d.Name(), ".md") {
			files = append(files, path)
		}
		return nil
	})
	sort.Strings(files)
	return files
}

// moveTaskFile renames a ticket across the private boundary, then records
// the move in its log. Rename first: an interruption leaves the ticket whole
// in one place, never in two.
//
// prep, when given, changes the ticket before it is written at its new place.
// A move is not work, so updated_at stays as it was (pin #79), unless prep
// changed the state.
func moveTaskFile(from, to, logMessage string, prep func(*task.Task)) error {
	if _, err := os.Stat(to); err == nil {
		return fmt.Errorf("%s already exists", to)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0755); err != nil {
		return err
	}
	if err := os.Rename(from, to); err != nil {
		return err
	}
	t, err := loadTask(to)
	if err != nil {
		return nil // moved intact; an unparseable ticket is doctor's finding
	}
	updated, state := t.UpdatedAt, t.State
	if prep != nil {
		prep(t)
	}
	addLog(t, logMessage)
	if t.State == state {
		t.UpdatedAt = updated
	}
	return t.Write(to)
}

func newShareCmd() *cobra.Command {
	var initScope, dryRun, allowFlagged bool
	var defaultVis string
	cmd := &cobra.Command{
		Use:   "share [ids]",
		Short: "Move tickets out of tasks/private so they travel with the repo",
		Long: "In a sharing scope a ticket lives in one place: tasks/ is tracked by git and tasks/private/ is ignored.\n" +
			"`pin share ID...` moves private tickets into tasks/. It refuses a ticket that depends on a private one.\n\n" +
			"A ticket that holds what looks like a credential (a private key header, a cloud or service token,\n" +
			"a bearer token, a password in a URL) is refused, naming the line and never printing the text.\n" +
			"A credential does not belong in a ticket, private or shared: take it out and say where it lives.\n" +
			"The patterns are few and high-confidence; pin is not a general secret scanner. If a flagged line\n" +
			"is not a credential, `pin share ID --allow-flagged` records that on the one ticket and shares it.\n" +
			"`pin share ID --dry-run` prints the whole text that would leave, flagged lines marked.\n\n" +
			"`pin share --init` prepares a scope for sharing: every existing ticket moves to tasks/private/,\n" +
			"the ignore lines are written, and nothing is shared until you name it. Use --dry-run to see the plan.\n\n" +
			"A shared ticket carries its log and its assignee, which name people as they appear here\n" +
			"(you@host). Set PIN_ACTOR to choose the name and keep a hostname out of a shared ticket.\n\n" +
			"pin never stages, commits or pushes. Sharing cannot be undone once a ticket is pushed.",
		Run: func(cmd *cobra.Command, args []string) {
			root, err := punchlistRoot()
			if err != nil {
				if printNotPunchlistError(err) {
					return
				}
				failf("Error locating scope: %v\n", err)
				return
			}
			if initScope {
				if len(args) > 0 {
					failf("pin share --init takes no ids; it moves every existing ticket to private\n")
					return
				}
				if err := runShareInit(root, defaultVis, dryRun); err != nil {
					failf("Error: %v\n", err)
				}
				return
			}
			if len(args) == 0 {
				failf("Give ticket ids to share, or --init to prepare the scope\n")
				return
			}
			ids, err := parseTaskIDs(args)
			if err != nil {
				failf("Invalid task IDs: %v\n", err)
				return
			}
			if allowFlagged && len(ids) != 1 {
				failf("--allow-flagged is a decision about one ticket: name exactly one id\n")
				return
			}
			if err := runMoveVisibility(root, ids, false, dryRun, allowFlagged); err != nil {
				failf("Error: %v\n", err)
			}
		},
	}
	cmd.Flags().BoolVar(&allowFlagged, "allow-flagged", false, "share one ticket although the credential scan flagged it (a false positive); recorded in its log")
	cmd.Flags().BoolVar(&initScope, "init", false, "prepare this scope for sharing (moves all existing tickets to private)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print the plan, change nothing")
	cmd.Flags().StringVar(&defaultVis, "default", visibilityPrivate, "with --init: where new tickets are born, private or shared")
	return cmd
}

func newPrivateCmd() *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "private [ids]",
		Short: "Move tickets into tasks/private so git no longer carries them",
		Long: "Moves tickets into tasks/private/, which git ignores. It refuses a ticket that a shared ticket depends on.\n\n" +
			"This stops future changes from leaving the machine. It does not recall anything: a ticket that was\n" +
			"already committed stays in the repo's history and in every clone.",
		Args: cobra.MinimumNArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			root, err := punchlistRoot()
			if err != nil {
				if printNotPunchlistError(err) {
					return
				}
				failf("Error locating scope: %v\n", err)
				return
			}
			ids, err := parseTaskIDs(args)
			if err != nil {
				failf("Invalid task IDs: %v\n", err)
				return
			}
			if err := runMoveVisibility(root, ids, true, dryRun, false); err != nil {
				failf("Error: %v\n", err)
			}
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print the plan, change nothing")
	return cmd
}

// runShareInit turns sharing on for a scope. It never exposes a ticket: every
// existing one goes to private, and the scope's owner then shares by name.
func runShareInit(root, defaultVis string, dryRun bool) error {
	if defaultVis != visibilityPrivate && defaultVis != visibilityShared {
		return fmt.Errorf("--default must be %s or %s", visibilityPrivate, visibilityShared)
	}
	if _, err := gitTopLevel(root); err != nil {
		return fmt.Errorf("sharing is by git, and this scope is %v", err)
	}
	c, err := loadCollab(root)
	if err != nil {
		return err
	}

	var toMove []string
	if !c.Sharing {
		for _, f := range listTaskFiles(root) {
			if !isPrivatePath(root, f) {
				toMove = append(toMove, f)
			}
		}
	}
	missing := missingIgnoreLines(root)

	verb := "Would"
	if !dryRun {
		verb = "Will"
	}
	if c.Sharing {
		fmt.Println("This scope already shares; existing tickets are left where they are.")
	} else {
		fmt.Printf("%s move %d existing ticket(s) to tasks/%s/ (nothing is shared until you name it).\n", verb, len(toMove), privateDirName)
	}
	if len(missing) > 0 {
		fmt.Printf("%s add to %s: %s\n", verb, filepath.Join(root, ".gitignore"), strings.Join(missing, "  "))
	}

	// what git will do with the shared side, said before anything moves
	if rule := gitIgnoreRule(root, "tasks/pin-probe.md"); rule != "" {
		fmt.Printf("Note: tasks/ is ignored as a whole by %s. Shared tickets will not travel until that rule is removed.\n", rule)
	}
	if rule := gitIgnoreRule(root, ".punchlist/config.yaml"); rule != "" {
		fmt.Printf("Note: .punchlist/ is ignored by %s. Other clones will not get this scope's settings until that rule is removed.\n", rule)
	}
	tracked := 0
	for _, f := range toMove {
		if rel, err := filepath.Rel(root, f); err == nil && gitTracked(root, rel) {
			tracked++
		}
	}
	if tracked > 0 {
		fmt.Printf("Note: %d of these tickets are already committed. Moving them to private stops future changes leaving,\n"+
			"      but the repo's history and every clone keep what was committed.\n", tracked)
	}

	if dryRun {
		fmt.Println("Dry run: nothing changed.")
		return nil
	}

	// ignore lines first: if this is interrupted, a ticket already moved is
	// already ignored
	if err := appendIgnoreLines(root, missing); err != nil {
		return err
	}
	if err := os.MkdirAll(privateTasksDir(root), 0755); err != nil {
		return err
	}
	for _, f := range toMove {
		to, err := counterpartPath(root, f, true)
		if err != nil {
			return err
		}
		if err := moveTaskFile(f, to, "Moved to private (pin share --init)", nil); err != nil {
			return fmt.Errorf("moving %s: %w", f, err)
		}
	}
	c.Sharing = true
	c.DefaultVisibility = defaultVis
	if c.MinPin == "" || versionLess(c.MinPin, collabMinPin) {
		c.MinPin = collabMinPin
	}
	if err := saveCollab(root, c); err != nil {
		return err
	}
	// a shared ticket needs an identity that survives a merge, and a number
	// two clones could both mint must not be in a shared file
	if err := setLocalNumbers(root); err != nil {
		return err
	}

	fmt.Printf("Sharing is on. New tickets are born %s, named by key and numbered per checkout.\n", defaultVis)
	fmt.Printf("Every pin that writes this scope must be %s or later: an older one knows nothing of the\n"+
		"private folder and writes new tickets to tasks/. `pin doctor` reports key_missing if one does.\n", collabMinPin)
	fmt.Println("Share a ticket with `pin share ID`. Install the commit guard with `pin hooks install`.")
	return nil
}

// missingIgnoreLines lists the ignore lines the scope's .gitignore lacks.
func missingIgnoreLines(root string) []string {
	return missingOf(root, ignoreLines)
}

func missingOf(root string, wanted []string) []string {
	raw, _ := os.ReadFile(filepath.Join(root, ".gitignore"))
	have := map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		have[strings.TrimSpace(line)] = true
	}
	var missing []string
	for _, line := range wanted {
		if !have[line] {
			missing = append(missing, line)
		}
	}
	return missing
}

// localStateIgnoreLines keep the machine-local folder (the number index) and
// the lock out of git. A scope with local numbers needs them whether or not
// it has private tickets: a committed index conflicts on the first merge and
// hands one clone's numbers to another.
var localStateIgnoreLines = []string{
	"/.punchlist/" + localDirName + "/",
	"/.punchlist/write.lock*",
}

// ensureLocalStateIgnored adds those lines when the scope is in a git work
// tree and lacks them. Outside git there is nothing to do.
func ensureLocalStateIgnored(root string) (added []string, err error) {
	if _, gitErr := gitTopLevel(root); gitErr != nil {
		return nil, nil
	}
	missing := missingOf(root, localStateIgnoreLines)
	return missing, appendIgnoreLines(root, missing)
}

func appendIgnoreLines(root string, lines []string) error {
	if len(lines) == 0 {
		return nil
	}
	path := filepath.Join(root, ".gitignore")
	raw, _ := os.ReadFile(path)
	var b strings.Builder
	b.Write(raw)
	if len(raw) > 0 && !strings.HasSuffix(string(raw), "\n") {
		b.WriteString("\n")
	}
	b.WriteString("\n## pin: private tickets and machine-local state never leave this machine\n")
	for _, line := range lines {
		b.WriteString(line + "\n")
	}
	return os.WriteFile(path, []byte(b.String()), 0644)
}

// runMoveVisibility shares or privatises a batch of tickets. The whole batch
// is checked before anything moves, so a refusal changes nothing.
//
// allowFlagged is the override for the credential scan (pin #66): the caller
// has made sure it comes with exactly one id.
func runMoveVisibility(root string, ids []int, toPrivate, dryRun, allowFlagged bool) error {
	if _, sharing := sharingScope(root); !sharing {
		// a scope whose tickets are tracked without `pin share --init` still
		// meets the commit guard, so the override must be reachable there
		if allowFlagged {
			path, err := findTaskFile(ids[0])
			if err != nil {
				return err
			}
			return allowFlaggedInPlace(ids[0], path, dryRun)
		}
		return fmt.Errorf("this scope does not share yet; run `pin share --init` first")
	}

	type move struct {
		id       int
		from, to string
		tsk      *task.Task
		text     string      // the file as it stands, for the credential scan
		flagged  []secretHit // hits no earlier override covers
	}
	inBatch := map[int]bool{}
	for _, id := range ids {
		inBatch[id] = true
	}

	var moves []move
	var sharedFlagged []string
	for _, id := range ids {
		path, err := findTaskFile(id)
		if err != nil {
			return err
		}
		if isPrivatePath(root, path) == toPrivate {
			where := "shared"
			if toPrivate {
				where = "private"
			}
			if allowFlagged {
				if err := allowFlaggedInPlace(id, path, dryRun); err != nil {
					return err
				}
				continue
			}
			fmt.Printf("Task %d is already %s.\n", id, where)
			if !toPrivate {
				// already in the tracked folder, so one commit from leaving
				if raw, readErr := os.ReadFile(path); readErr == nil {
					if t, perr := loadTask(path); perr == nil {
						if hits := unallowedHits(scanSecrets(string(raw)), t.ScanAllow); len(hits) > 0 {
							sharedFlagged = append(sharedFlagged, fmt.Sprintf("task %d is already shared and holds what the credential scan flags: %s", id, describeHits(hits)))
						}
					}
				}
			}
			continue
		}
		t, err := loadTask(path)
		if err != nil {
			return fmt.Errorf("task %d: %w", id, err)
		}
		to, err := counterpartPath(root, path, toPrivate)
		if err != nil {
			return err
		}
		if _, statErr := os.Stat(to); statErr == nil {
			if private, twin := privateTwins(root)[to]; twin && private == path {
				return fmt.Errorf("nothing was moved: task %d is already in tasks/ on this branch (%s is tracked here) as well as private. To keep it shared here, fold what you need from the private copy into that file and delete the private copy; `pin doctor` reports shared_and_private", id, filepath.Base(to))
			}
			return fmt.Errorf("nothing was moved: task %d cannot move because %s already exists", id, to)
		}
		m := move{id: id, from: path, to: to, tsk: t}
		if !toPrivate {
			raw, err := os.ReadFile(path)
			if err != nil {
				return fmt.Errorf("task %d: %w", id, err)
			}
			m.text = string(raw)
			m.flagged = unallowedHits(scanSecrets(m.text), t.ScanAllow)
		}
		moves = append(moves, m)
	}

	// a shared ticket may not depend on a private one, in either direction
	// of travel; tickets moving together in this batch are judged together
	var refusals []string
	if toPrivate {
		leaving := map[int]bool{}
		for _, m := range moves {
			leaving[m.id] = true
		}
		for _, f := range listTaskFiles(root) {
			if isPrivatePath(root, f) {
				continue
			}
			t, err := loadTask(f)
			if err != nil || leaving[t.ID] {
				continue
			}
			for _, dep := range t.DepNumbers {
				if leaving[dep] {
					refusals = append(refusals, fmt.Sprintf("task %d cannot go private: shared task %d (%s) depends on it", dep, t.ID, t.Title))
				}
			}
		}
	} else {
		for _, m := range moves {
			for _, dep := range m.tsk.DepNumbers {
				if inBatch[dep] {
					continue
				}
				depPath, err := findTaskFile(dep)
				if err != nil {
					continue // a dangling dependency is doctor's finding, not a privacy fault
				}
				if isPrivatePath(root, depPath) {
					title := ""
					if dt, perr := loadTask(depPath); perr == nil {
						title = " (" + dt.Title + ")"
					}
					refusals = append(refusals, fmt.Sprintf("task %d cannot be shared: it depends on private task %d%s; share that too, or drop the dependency", m.id, dep, title))
				}
			}
		}
	}
	sort.Strings(refusals)

	// what the ticket holds (pin #66): the whole file leaves, earlier notes
	// and log included, so a credential pasted while it was private goes too
	flaggedRefusals := sharedFlagged
	if !allowFlagged {
		for _, m := range moves {
			if len(m.flagged) > 0 {
				why := fmt.Sprintf("task %d cannot be shared: %s", m.id, describeHits(m.flagged))
				if titleHit(m.text, m.flagged) {
					why += " (it is in the title, so the file name holds it too: the ticket needs a new title and file name)"
				}
				flaggedRefusals = append(flaggedRefusals, why)
			}
		}
	}
	if len(flaggedRefusals) > 0 {
		flaggedRefusals = append(flaggedRefusals,
			"A credential does not belong in a ticket, private or shared: take it out and say where it lives.",
			"If a line is not a credential, share that one ticket with: pin share ID --allow-flagged")
	}
	if dryRun {
		// the dry run prints the text first, so a credential refusal is
		// reported after the text it is about
		if len(refusals) > 0 {
			return fmt.Errorf("nothing was moved:\n  %s", strings.Join(refusals, "\n  "))
		}
	} else if all := append(refusals, flaggedRefusals...); len(all) > 0 {
		return fmt.Errorf("nothing was moved:\n  %s", strings.Join(all, "\n  "))
	}

	for _, m := range moves {
		rel, _ := filepath.Rel(root, m.from)
		relTo, _ := filepath.Rel(root, m.to)
		if toPrivate {
			if hash := gitLastCommit(root, rel); hash != "" {
				fmt.Fprintf(os.Stderr, "Warning: task %d was committed (last in %s). Making it private stops future changes leaving,\n"+
					"         but the repo's history and every clone keep what was committed.\n", m.id, hash)
			}
		}
		if titleHit(m.text, m.flagged) {
			// the file name is made from the title
			rel, relTo = withheldPath(rel), withheldPath(relTo)
		}
		if dryRun {
			fmt.Printf("Would move task %d: %s -> %s\n", m.id, rel, relTo)
			if !toPrivate {
				// the whole text that would leave, so it can be read first
				fmt.Printf("The text that would become shared (%d line(s) flagged by the credential scan):\n", countLines(m.flagged))
				fmt.Print(maskedText(m.text, m.flagged))
			}
			continue
		}
		message := "Shared: moved out of private"
		if toPrivate {
			message = "Made private: moved out of the shared folder"
		}
		var prep func(*task.Task)
		if allowFlagged && len(m.flagged) > 0 {
			flagged := m.flagged
			message = "Shared: moved out of private. " + allowanceLogMessage(flagged)
			prep = func(t *task.Task) { recordAllowance(t, flagged) }
		}
		proposed := false
		if !toPrivate && triageHolds(root) {
			// triage (pin #63): sharing is how a private ticket enters the
			// backlog everyone sees, so it waits like a new one would
			inner := prep
			prep = func(t *task.Task) {
				if inner != nil {
					inner(t)
				}
				if openState(t.State) {
					old := t.State
					held := proposedState()
					changeState(t, held)
					addLog(t, fmt.Sprintf("State changed from %s to %s", old, held))
					proposed = true
				}
			}
		}
		if err := moveTaskFile(m.from, m.to, message, prep); err != nil {
			return fmt.Errorf("task %d: %w", m.id, err)
		}
		fmt.Printf("Moved task %d: %s -> %s\n", m.id, rel, relTo)
		if proposed {
			fmt.Fprintf(os.Stderr, "Note: task %d is now PROPOSED: %s\n", m.id, proposedNote)
		}
	}
	if dryRun {
		fmt.Println("Dry run: nothing changed.")
		if len(flaggedRefusals) > 0 {
			return fmt.Errorf("the share would be refused:\n  %s", strings.Join(flaggedRefusals, "\n  "))
		}
	} else if !toPrivate && len(moves) > 0 {
		fmt.Println("The whole ticket is now shared, its notes and log included. Read it before you commit.")
		fmt.Println("Private notes (pin note --private) are not part of the ticket and stay on this machine.")
	}
	return nil
}

// countLines is how many distinct lines a set of hits touches.
func countLines(hits []secretHit) int {
	seen := map[int]bool{}
	for _, h := range hits {
		seen[h.Line] = true
	}
	return len(seen)
}

// recordAllowance writes the fingerprints of the given hits into the ticket,
// so the same text passes the scan from now on and anything added later does
// not.
func recordAllowance(t *task.Task, hits []secretHit) {
	have := map[string]bool{}
	for _, a := range t.ScanAllow {
		have[a] = true
	}
	for _, h := range hits {
		if !have[h.Fingerprint] {
			have[h.Fingerprint] = true
			t.ScanAllow = append(t.ScanAllow, h.Fingerprint)
		}
	}
	sort.Strings(t.ScanAllow)
}

// allowanceLogMessage is the log line for an override. It names the kinds and
// how many, never the lines' text; the actor is added by the log itself.
func allowanceLogMessage(hits []secretHit) string {
	kinds := map[string]int{}
	for _, h := range hits {
		kinds[h.Label]++
	}
	names := make([]string, 0, len(kinds))
	for k := range kinds {
		names = append(names, k)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, k := range names {
		parts = append(parts, fmt.Sprintf("%d %s", kinds[k], k))
	}
	return "Credential scan overridden (--allow-flagged) for " + strings.Join(parts, ", ")
}

// allowFlaggedInPlace records the override on a ticket that already sits in
// the tracked folder: one born shared, or one that gained a flagged line
// after it was shared and was then stopped by the commit guard.
func allowFlaggedInPlace(id int, path string, dryRun bool) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("task %d: %w", id, err)
	}
	t, err := loadTask(path)
	if err != nil {
		return fmt.Errorf("task %d: %w", id, err)
	}
	flagged := unallowedHits(scanSecrets(string(raw)), t.ScanAllow)
	if len(flagged) == 0 {
		fmt.Printf("Task %d: the credential scan flags nothing, so there is nothing to override.\n", id)
		return nil
	}
	if dryRun {
		fmt.Printf("Would record an override on task %d: %s\n", id, describeHits(flagged))
		fmt.Print(maskedText(string(raw), flagged))
		fmt.Println("Dry run: nothing changed.")
		return nil
	}
	recordAllowance(t, flagged)
	addLog(t, allowanceLogMessage(flagged))
	if err := t.Write(path); err != nil {
		return err
	}
	fmt.Printf("Task %d: override recorded for %s.\n", id, describeHits(flagged))
	return nil
}
