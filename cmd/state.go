package cmd

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"punchlist/config"
	"punchlist/task"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

// handleHelpFlag short-circuits state commands that have DisableFlagParsing set,
// so users can still run `pin todo --help` etc. Returns true if help was shown
// and the caller should return.
func handleHelpFlag(cmd *cobra.Command, args []string) bool {
	if wantsHelp(args) {
		_ = cmd.Help()
		return true
	}
	return false
}

// wantsHelp reports a --help/-h token that is not the value of a creation
// flag (`--problem -h` is text, not a help request).
func wantsHelp(args []string) bool {
	if rest, _, err := parseCreateFlags(args); err == nil {
		args = rest
	}
	for _, a := range args {
		if a == "--help" || a == "-h" {
			return true
		}
	}
	return false
}

// locate a task file by id prefix. Walks tasks/ recursively so by-id
// resolution agrees with pin ls, which lists tasks in subfolders too —
// a top-level-only ReadDir here made every by-id command fail on tasks
// that ls had just shown (futhark bridge punchlist deck, 2026-07-15).
func findTaskFile(id int) (string, error) {
	path, err := findTaskFileUnguarded(id)
	if err != nil {
		return "", err
	}
	if conflicts := syncConflicts(path); len(conflicts) > 0 {
		return "", conflictError(id, conflicts)
	}
	return path, nil
}

// syncConflicts lists the Syncthing conflict copies of a task file: the
// siblings named <task>.sync-conflict-<stamp>-<device>.md that a lost
// concurrent write leaves behind.
func syncConflicts(path string) []string {
	base := strings.TrimSuffix(path, ".md")
	matches, _ := filepath.Glob(strings.NewReplacer("[", "[[]", "*", "[*]", "?", "[?]").Replace(base) + ".sync-conflict-*")
	return matches
}

func conflictError(id int, conflicts []string) error {
	return codedError{codeConflict, fmt.Errorf("task %d has a Syncthing conflict copy, so a concurrent write lost data: %s. Do not repair it from several sessions at once; one session runs `pin resolve --sync %d`, which merges the copy back and sets it aside (pin #75)", id, strings.Join(conflicts, ", "), id)}
}

func findTaskFileUnguarded(id int) (string, error) {
	tasksPath, err := tasksDir()
	if err != nil {
		return "", err
	}

	// a local number (a task named by key) is found through the index
	localPath, isLocal, localErr := fileForLocalNumber(filepath.Dir(tasksPath), id)

	var matches []string
	err = filepath.WalkDir(tasksPath, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".md") {
			return nil
		}
		prefix := strings.SplitN(d.Name(), "-", 2)[0]
		parsedID, convErr := strconv.Atoi(prefix)
		if convErr != nil || parsedID != id {
			return nil
		}
		matches = append(matches, path)
		return nil
	})
	if err != nil {
		return "", err
	}

	if isLocal {
		// A numbered file that holds the very key this number is indexed to
		// is the same task, part way through its migration to a key name
		// (pin #59): the index is seeded before the files are renamed. So is
		// one with no key whose number and creation time derive that key: a
		// migrated task put back to its old form by git.
		indexed := scopeIndex(filepath.Dir(tasksPath)).byNum[id]
		others := matches[:0:0]
		for _, m := range matches {
			if sameLegacyTask(m, indexed) {
				if localErr != nil || localPath == "" {
					localPath, localErr = m, nil
				}
				continue
			}
			others = append(others, m)
		}
		matches = others
		if len(matches) > 0 {
			// A numbered file arrived (from a branch older than this scope's
			// switch to local numbers) holding a number this checkout had
			// already given out. Neither is guessed.
			return "", codedError{codeAmbiguous, fmt.Errorf("task ID %d is ambiguous: it is this checkout's number for a key-named task and also the shared number of %s; repair with `pin renumber --collisions`, which gives the numbered file a key", id, strings.Join(matches, ", "))}
		}
		return localPath, localErr
	}

	switch len(matches) {
	case 0:
		return "", fmt.Errorf("task with ID %d %w", id, errTaskNotFound)
	case 1:
		return matches[0], nil
	default:
		for _, m := range matches {
			if strings.Contains(filepath.Base(m), ".sync-conflict-") {
				live := filepath.Join(filepath.Dir(m), strings.SplitN(filepath.Base(m), ".sync-conflict-", 2)[0]+".md")
				return "", conflictError(id, syncConflicts(live))
			}
		}
		if root, err := punchlistRoot(); err == nil {
			if private, ok := privateTwin(root, matches); ok {
				return private, nil
			}
		}
		// nothing enforces id uniqueness across subfolders; refuse to guess
		return "", codedError{codeAmbiguous, fmt.Errorf("task ID %d is ambiguous (%d files): %s; repair with `pin renumber --collisions`", id, len(matches), strings.Join(matches, ", "))}
	}
}

// create the todo command
func newTodoCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "todo [id]",
		Aliases: []string{"TODO"},
		Short:   "Move a task back to TODO, or create one (use --ticket for a Problem/Approach/Acceptance scaffold)",
		Long:    "Move tasks back to TODO by id, or create a task from a title and modifiers.\n\n" + createFlagsHelp,
		Args:    cobra.MinimumNArgs(1),
		// Allow titles that begin with `--` (e.g. `pin todo "--rerun the orca cycle"`)
		// to pass through cobra's flag parser as plain args. State-creation commands
		// take only IDs and titles; no command-specific flags. `pin <verb> --help`
		// still works because cobra's help command runs at the parent level.
		DisableFlagParsing: true,
		Run: func(cmd *cobra.Command, args []string) {
			if handleHelpFlag(cmd, args) {
				return
			}
			ids, err := parseTaskIDs(args)
			if err != nil {
				if shouldCreateStateFromArgs(args) {
					if err := createTaskFromArgs(append([]string{string(task.StateTodo)}, args...)); err != nil {
						failf("Failed to create todo task: %v\n", err)
					}
					return
				}
				failf("Invalid task IDs: %v\n", err)
				return
			}
			updateTaskState(ids, task.StateTodo)
		},
	}
}

// create the start command
func newStartCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "start [id]",
		Aliases: []string{"begun", "BEGUN", "START"},
		Short:   "Start a task",
		Args:    cobra.MinimumNArgs(1),
		// Allow titles that begin with `--` (e.g. `pin todo "--rerun the orca cycle"`)
		// to pass through cobra's flag parser as plain args. State-creation commands
		// take only IDs and titles; no command-specific flags. `pin <verb> --help`
		// still works because cobra's help command runs at the parent level.
		DisableFlagParsing: true,
		Run: func(cmd *cobra.Command, args []string) {
			// parse one or many ids
			if handleHelpFlag(cmd, args) {
				return
			}
			ids, err := parseTaskIDs(args)
			if err != nil {
				if shouldCreateStateFromArgs(args) {
					if err := createTaskFromArgs(append([]string{string(task.StateBegun)}, args...)); err != nil {
						failf("Failed to create begun task: %v\n", err)
					}
					return
				}
				failf("Invalid task IDs: %v\n", err)
				return
			}
			updateTaskState(ids, task.StateBegun)
		},
	}
}

// create the done command
func newDoneCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "done [id]",
		Aliases: []string{"DONE"},
		Short:   "Complete a task (as:already-satisfied when other work had already done it)",
		Long: "Complete tasks by id, or create one already done from a title.\n\n" +
			"A finished task records how it ended: resolution: changed. When other work had\n" +
			"already done it, say so:\n\n  pin done 12 as:already-satisfied\n",
		Args: cobra.MinimumNArgs(1),
		// Allow titles that begin with `--` (e.g. `pin todo "--rerun the orca cycle"`)
		// to pass through cobra's flag parser as plain args. State-creation commands
		// take only IDs and titles; no command-specific flags. `pin <verb> --help`
		// still works because cobra's help command runs at the parent level.
		DisableFlagParsing: true,
		Run: func(cmd *cobra.Command, args []string) {
			// parse one or many ids
			if handleHelpFlag(cmd, args) {
				return
			}
			args, resolution, err := takeResolution(args, true)
			if err != nil {
				failf("%v\n", err)
				return
			}
			ids, err := parseTaskIDs(args)
			if err != nil {
				if shouldCreateStateFromArgs(args) {
					if err := createTaskFromArgs(withReason(append([]string{string(task.StateDone)}, args...), resolution)); err != nil {
						failf("Failed to create done task: %v\n", err)
					}
					return
				}
				failf("Invalid task IDs: %v\n", err)
				return
			}
			closeTasks(ids, task.StateDone, resolution)
		},
	}
}

func shouldCreateStateFromArgs(args []string) bool {
	// creation flags and their values (--body-file -, --acceptance "5") are not
	// ids or title words; judge the remaining tokens. A malformed creation flag
	// routes to creation so its error names the flag (pin #21).
	rest, _, err := parseCreateFlags(args)
	if err != nil {
		return true
	}
	args = rest
	if len(args) == 0 {
		return false
	}

	first := strings.TrimSpace(args[0])
	if strings.HasPrefix(first, "[") {
		return false
	}

	hasValidID := false
	hasNonID := false
	sawKeyPrefix := false
	for _, arg := range args {
		token := strings.TrimSpace(arg)
		if token == "" {
			continue
		}
		if isValidIDToken(token) {
			hasValidID = true
			continue
		}
		if isPotentialIDToken(token) {
			return false
		}
		if isKeyPrefixHit(token) {
			sawKeyPrefix = true
			continue
		}
		hasNonID = true
	}

	// Words that are all key prefixes read as a mistyped reference, so refuse
	// (the caller reports which key was meant) instead of minting a task with
	// that title. Beside a plain word, a prefix-shaped word is just a word.
	if sawKeyPrefix && !hasNonID {
		return false
	}

	return hasNonID && !hasValidID
}

func isValidIDToken(token string) bool {
	if token == "" {
		return false
	}
	if strings.Count(token, "-") == 1 {
		parts := strings.SplitN(token, "-", 2)
		if parts[0] == "" || parts[1] == "" {
			return false
		}
		return isAllDigits(parts[0]) && isAllDigits(parts[1])
	}
	if strings.Contains(token, "-") {
		return false
	}
	// a number, or the full key of a task that exists in this scope
	return isAllDigits(token) || isExactKey(token)
}

func isPotentialIDToken(token string) bool {
	if token == "" {
		return false
	}
	for _, r := range token {
		if r == '-' {
			continue
		}
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func isAllDigits(token string) bool {
	if token == "" {
		return false
	}
	for _, r := range token {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// create the notdo command. `defer` is NOT an alias: DEFER is its own state
// (parked, may come back) and NOTDO is a terminal verdict (won't do). Until
// pin#45 (2026-09-24) `pin defer N` silently wrote NOTDO — the cobra alias
// shadowed the catalog's DEFER token before the generic `pin <STATE> <ids>`
// path could resolve it.
func newNotDoCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "notdo [id]",
		Aliases: []string{"NOTDO"},
		Short:   "Close a task without doing it, and say why (as:duplicate, as:aged-out, as:not-to-be-fixed ...)",
		Long: "Close tasks without doing them.\n\nSay how each ended, so the closure can be read later:\n\n" +
			"  pin notdo 12 as:not-to-be-fixed    a decision not to do it (ntbf)\n" +
			"  pin notdo 12 as:duplicate          another ticket covers it (dupe)\n" +
			"  pin notdo 12 as:behaves-correctly  there was no problem\n" +
			"  pin notdo 12 as:cannot-reproduce   the problem could not be found\n" +
			"  pin notdo 12 as:insufficient-information\n" +
			"  pin notdo 12 as:third-party        it is someone else's to do\n" +
			"  pin notdo 12 as:aged-out           closed by a rule because nobody touched it\n\n" +
			"A notdo with no reason is refused. A scope can stop asking with\nrequire_resolution: false in .punchlist/config.yaml.\n",
		Args: cobra.MinimumNArgs(1),
		// Allow titles that begin with `--` (e.g. `pin todo "--rerun the orca cycle"`)
		// to pass through cobra's flag parser as plain args. State-creation commands
		// take only IDs and titles; no command-specific flags. `pin <verb> --help`
		// still works because cobra's help command runs at the parent level.
		DisableFlagParsing: true,
		Run: func(cmd *cobra.Command, args []string) {
			// parse one or many ids
			if handleHelpFlag(cmd, args) {
				return
			}
			args, resolution, err := takeResolution(args, false)
			if err != nil {
				failf("%v\n", err)
				return
			}
			ids, err := parseTaskIDs(args)
			if err != nil {
				if shouldCreateStateFromArgs(args) {
					if err := createTaskFromArgs(withReason(append([]string{string(task.StateNotDo)}, args...), resolution)); err != nil {
						failf("Failed to create notdo task: %v\n", err)
					}
					return
				}
				failf("Invalid task IDs: %v\n", err)
				return
			}
			if resolution == "" && resolutionRequired() {
				failf("Say why it is not being done: pin notdo %s as:REASON, where REASON is one of %s. (A scope can stop asking with require_resolution: false in .punchlist/config.yaml.)\n",
					strings.Join(args, " "), strings.Join(task.ResolutionsFor(false), ", "))
				return
			}
			closeTasks(ids, task.StateNotDo, resolution)
		},
	}
}

// create the defer command: park a task (state DEFER) without closing it.
// The target state is resolved through the project's state catalog so a
// config that spells DEFER differently (or lacks it) fails loudly rather
// than minting a state the catalog does not know.
func newDeferCmd() *cobra.Command {
	return &cobra.Command{
		Use:                `defer [id...] ["reason"]`,
		Aliases:            []string{"DEFER", "park", "PARK"},
		Short:              "Park a task as deferred (DEFER — not closed, may come back)",
		Args:               cobra.MinimumNArgs(1),
		DisableFlagParsing: true,
		Run: func(cmd *cobra.Command, args []string) {
			if handleHelpFlag(cmd, args) {
				return
			}
			target, err := resolveConfiguredState(string(task.StateDefer))
			if err != nil {
				failf("%v\n", err)
				return
			}
			// a last argument of several words is why it is parked
			// (pin #9). One word is not taken as a reason: it is more
			// likely a mistyped id.
			reason := ""
			if n := len(args); n > 1 && strings.ContainsAny(strings.TrimSpace(args[n-1]), " \t") {
				if _, err := parseTaskIDs(args[:n-1]); err == nil {
					reason = strings.Join(strings.Fields(args[n-1]), " ")
					args = args[:n-1]
				}
			}
			ids, err := parseTaskIDs(args)
			if err != nil {
				if shouldCreateStateFromArgs(args) {
					if err := createTaskFromArgs(append([]string{string(target)}, args...)); err != nil {
						failf("Failed to create deferred task: %v\n", err)
					}
					return
				}
				failf("Invalid task IDs: %v\n", err)
				return
			}
			for _, id := range ids {
				if err := updateTaskStateSingle(id, target); err != nil {
					if printNotPunchlistError(err) {
						return
					}
					failf("Error updating task %d: %v\n", id, err)
					continue
				}
				if reason != "" {
					if err := logDeferReason(id, reason); err != nil {
						failf("Task %d was deferred, but the reason was not recorded: %v\n", id, err)
					}
				}
			}
		},
	}
}

func logDeferReason(id int, reason string) error {
	root, err := punchlistRoot()
	if err != nil {
		return err
	}
	return withProjectWriteLock(root, func() error {
		path, err := findTaskFile(id)
		if err != nil {
			return err
		}
		t, err := loadTask(path)
		if err != nil {
			return err
		}
		addLog(t, "Deferred: "+reason)
		return t.Write(path)
	})
}

// create the propose command: a ticket for someone else to accept (pin #63).
func newProposeCmd() *cobra.Command {
	return &cobra.Command{
		Use:                "propose [id]",
		Aliases:            []string{"PROPOSE", "proposed", "PROPOSED"},
		Short:              "Propose a task (PROPOSED: not in the ready list until someone accepts it)",
		Args:               cobra.MinimumNArgs(1),
		DisableFlagParsing: true,
		Run: func(cmd *cobra.Command, args []string) {
			if handleHelpFlag(cmd, args) {
				return
			}
			target, err := resolveConfiguredState(string(task.StateProposed))
			if err != nil {
				failf("%v\n", err)
				return
			}
			ids, err := parseTaskIDs(args)
			if err != nil {
				if shouldCreateStateFromArgs(args) {
					if err := createTaskFromArgs(append([]string{string(target)}, args...)); err != nil {
						failf("Failed to create proposed task: %v\n", err)
					}
					return
				}
				failf("Invalid task IDs: %v\n", err)
				return
			}
			updateTaskState(ids, target)
		},
	}
}

// resolveConfiguredState maps a canonical state token through the project's
// state catalog, refusing tokens the catalog does not know.
func resolveConfiguredState(token string) (task.State, error) {
	catalog, err := loadStateCatalog()
	if err != nil {
		return "", fmt.Errorf("Error loading state config: %w", err)
	}
	canonical, known := catalog.Resolve(token)
	if !known {
		return "", fmt.Errorf("state %q is not configured for this punchlist (known: %s)", token, stateTokenList(catalog))
	}
	return task.State(canonical), nil
}

// create the block command
func newBlockCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "block [id]",
		Aliases: []string{"BLOCK", "waiting", "WAITING"},
		Short:   "Change a task's status to BLOCKED",
		Args:    cobra.MinimumNArgs(1),
		// Allow titles that begin with `--` (e.g. `pin todo "--rerun the orca cycle"`)
		// to pass through cobra's flag parser as plain args. State-creation commands
		// take only IDs and titles; no command-specific flags. `pin <verb> --help`
		// still works because cobra's help command runs at the parent level.
		DisableFlagParsing: true,
		Run: func(cmd *cobra.Command, args []string) {
			// parse one or many ids
			if handleHelpFlag(cmd, args) {
				return
			}
			ids, err := parseTaskIDs(args)
			if err != nil {
				if shouldCreateStateFromArgs(args) {
					if err := createTaskFromArgs(append([]string{string(task.StateBlock)}, args...)); err != nil {
						failf("Failed to create block task: %v\n", err)
					}
					return
				}
				failf("Invalid task IDs: %v\n", err)
				return
			}
			updateTaskState(ids, task.StateBlock)
		},
	}
}

// create the confirm command
func newConfirmCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "confirm [id]",
		Aliases: []string{"CONFIRM", "followup", "FOLLOWUP", "review", "REVIEW"},
		Short:   "Mark a task as needing confirmation (only in a scope whose config lists a FOLLOWUP state)",
		Long: "Move tasks to the scope's FOLLOWUP state (also spelled CONFIRM).\n\n" +
			"pin no longer ships this state: a scope made before 1.4 has it in its config.yaml and\n" +
			"keeps it, and any scope can add it. Where it is absent this command says how.",
		Args: cobra.MinimumNArgs(1),
		// Allow titles that begin with `--` (e.g. `pin todo "--rerun the orca cycle"`)
		// to pass through cobra's flag parser as plain args. State-creation commands
		// take only IDs and titles; no command-specific flags. `pin <verb> --help`
		// still works because cobra's help command runs at the parent level.
		DisableFlagParsing: true,
		Run: func(cmd *cobra.Command, args []string) {
			// parse one or many ids
			if handleHelpFlag(cmd, args) {
				return
			}
			target, ok := followupState()
			if !ok {
				failf("%s", noFollowupMessage)
				return
			}
			ids, err := parseTaskIDs(args)
			if err != nil {
				if shouldCreateStateFromArgs(args) {
					if err := createTaskFromArgs(append([]string{string(target)}, args...)); err != nil {
						failf("Failed to create confirm task: %v\n", err)
					}
					return
				}
				failf("Invalid task IDs: %v\n", err)
				return
			}
			updateTaskState(ids, target)
		},
	}
}

// followupState is the scope's FOLLOWUP state under whichever name its
// config gives it, if it has one.
func followupState() (task.State, bool) {
	catalog, err := loadStateCatalog()
	if err != nil {
		return "", false
	}
	for _, token := range []string{"FOLLOWUP", "CONFIRM", "REVIEW"} {
		if canonical, known := catalog.Resolve(token); known {
			return task.State(canonical), true
		}
	}
	return "", false
}

const noFollowupMessage = `This scope has no FOLLOWUP state. pin no longer ships one, because it held three meanings:

  waiting on someone      pin block ID, and note who you are waiting on
  someone else's promise  not a ticket: keep it in the record of the meeting where it was said
  check this again later  pin defer ID, or give it a due date

To have the state in this scope anyway, add it under "states:" in .punchlist/config.yaml:

    - name: FOLLOWUP
      aliases: [followup, CONFIRM, confirm]
      tui_hotkey: f
`

// update multiple tasks to a new state
// takeResolution pulls an `as:REASON` word out of a close command's
// arguments and checks it fits the close: a done reason with done, a
// not-done reason with notdo.
func takeResolution(args []string, done bool) (rest []string, resolution string, err error) {
	for _, a := range args {
		lower := strings.ToLower(a)
		if !strings.HasPrefix(lower, "as:") {
			rest = append(rest, a)
			continue
		}
		if resolution != "" {
			return nil, "", fmt.Errorf("give one reason, not two (as:%s and %s)", resolution, a)
		}
		r, perr := task.ParseResolution(a[3:])
		if perr != nil {
			return nil, "", perr
		}
		if task.ResolutionIsDone(r) != done {
			if done {
				return nil, "", fmt.Errorf("%q means the work was not done; use `pin notdo ... as:%s`", r, r)
			}
			return nil, "", fmt.Errorf("%q means the work was done; use `pin done ... as:%s`", r, r)
		}
		resolution = r
	}
	return rest, resolution, nil
}

// withReason puts a reason taken off a close command back on a create.
func withReason(args []string, resolution string) []string {
	if resolution == "" {
		return args
	}
	return append(args, "as:"+resolution)
}

// resolutionRequired reports whether a notdo must say how the ticket ended.
// It must, unless the scope's config says require_resolution: false. A
// closure with no reason cannot be read later, so asking is the default and
// not asking is the setting.
func resolutionRequired() bool {
	cfg, err := config.LoadConfig()
	if err != nil || cfg == nil || cfg.RequireResolution == nil {
		return true
	}
	return *cfg.RequireResolution
}

// closeTasks moves tasks to a closed state and records how each ended.
func closeTasks(ids []int, newState task.State, resolution string) {
	for _, id := range ids {
		if err := updateTaskStateSingle(id, newState); err != nil {
			if printNotPunchlistError(err) {
				return
			}
			failf("Error updating task %d: %v\n", id, err)
			continue
		}
		if resolution == "" {
			continue
		}
		if err := setResolution(id, resolution); err != nil {
			failf("Error recording how task %d ended: %v\n", id, err)
		}
	}
}

// setResolution records how a closed task ended, with a log line.
func setResolution(id int, resolution string) error {
	taskPath, err := findTaskFile(id)
	if err != nil {
		return err
	}
	t, err := loadTask(taskPath)
	if err != nil {
		return err
	}
	if t.Resolution == resolution {
		return nil
	}
	t.Resolution = resolution
	if resolution != "duplicate" {
		t.DuplicateOf = "" // a ticket closed for another reason is no longer a copy of one
	}
	addLog(t, "Resolved as "+resolution)
	if err := t.Write(taskPath); err != nil {
		return err
	}
	fmt.Printf("Task %d resolved as %s\n", id, resolution)
	return nil
}

func updateTaskState(ids []int, newState task.State) {
	for _, id := range ids {
		if err := updateTaskStateSingle(id, newState); err != nil {
			if printNotPunchlistError(err) {
				return
			}
			failf("Error updating task %d: %v\n", id, err)
		}
	}
}

// update a single task's state and timestamps
func updateTaskStateSingle(id int, newState task.State) error {
	taskPath, err := findTaskFile(id)
	if err != nil {
		return err
	}

	t, err := loadTask(taskPath)
	if err != nil {
		return err
	}

	oldState := t.State
	if was := stateRoleOf(oldState); (was == "PROPOSED" || was == "NOTDO") && openState(newState) {
		if root, rootErr := punchlistRoot(); rootErr == nil && triageHolds(root) {
			fmt.Fprintf(os.Stderr, "Note: task %d was "+was+" and you are not one of this scope's maintainers. Accepting is advisory, like a claim: it is logged under your name, and `pin doctor` lists the ticket until a maintainer accepts it.\n", id)
		}
	}
	if oldState != newState {
		changeState(t, newState)
		addLog(t, fmt.Sprintf("State changed from %s to %s", oldState, newState))
		noteUnverifiedClose(t, oldState, newState)
	}
	if newState == task.StateBegun {
		if was := claimTask(t); was != "" {
			fmt.Fprint(os.Stderr, stripControl(fmt.Sprintf("Note: task %d was assigned to %s and is now assigned to %s. A claim is advisory: check with them.\n", id, was, t.Assignee)))
		}
	}

	if err := t.Write(taskPath); err != nil {
		return err
	}

	fmt.Printf("Task %d moved to %s\n", id, newState)
	return nil
}
