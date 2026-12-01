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
func moveTaskFile(from, to, logMessage string) error {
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
	addLog(t, logMessage)
	return t.Write(to)
}

func newShareCmd() *cobra.Command {
	var initScope, dryRun bool
	var defaultVis string
	cmd := &cobra.Command{
		Use:   "share [ids]",
		Short: "Move tickets out of tasks/private so they travel with the repo",
		Long: "In a sharing scope a ticket lives in one place: tasks/ is tracked by git and tasks/private/ is ignored.\n" +
			"`pin share ID...` moves private tickets into tasks/. It refuses a ticket that depends on a private one.\n\n" +
			"`pin share --init` prepares a scope for sharing: every existing ticket moves to tasks/private/,\n" +
			"the ignore lines are written, and nothing is shared until you name it. Use --dry-run to see the plan.\n\n" +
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
			if err := runMoveVisibility(root, ids, false, dryRun); err != nil {
				failf("Error: %v\n", err)
			}
		},
	}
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
			if err := runMoveVisibility(root, ids, true, dryRun); err != nil {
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
		if err := moveTaskFile(f, to, "Moved to private (pin share --init)"); err != nil {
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
func runMoveVisibility(root string, ids []int, toPrivate, dryRun bool) error {
	if _, sharing := sharingScope(root); !sharing {
		return fmt.Errorf("this scope does not share yet; run `pin share --init` first")
	}

	type move struct {
		id       int
		from, to string
		tsk      *task.Task
	}
	inBatch := map[int]bool{}
	for _, id := range ids {
		inBatch[id] = true
	}

	var moves []move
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
			fmt.Printf("Task %d is already %s.\n", id, where)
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
			return fmt.Errorf("nothing was moved: task %d cannot move because %s already exists", id, to)
		}
		moves = append(moves, move{id: id, from: path, to: to, tsk: t})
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
	if len(refusals) > 0 {
		sort.Strings(refusals)
		return fmt.Errorf("nothing was moved:\n  %s", strings.Join(refusals, "\n  "))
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
		if dryRun {
			fmt.Printf("Would move task %d: %s -> %s\n", m.id, rel, relTo)
			continue
		}
		message := "Shared: moved out of private"
		if toPrivate {
			message = "Made private: moved out of the shared folder"
		}
		if err := moveTaskFile(m.from, m.to, message); err != nil {
			return fmt.Errorf("task %d: %w", m.id, err)
		}
		fmt.Printf("Moved task %d: %s -> %s\n", m.id, rel, relTo)
	}
	if dryRun {
		fmt.Println("Dry run: nothing changed.")
	} else if !toPrivate && len(moves) > 0 {
		fmt.Println("The whole ticket is now shared, its notes and log included. Read it before you commit.")
	}
	return nil
}
