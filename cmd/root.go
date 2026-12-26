package cmd

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"punchlist/config"
	"punchlist/task"
)

// build the root command and all subcommands
func NewRootCmd() *cobra.Command {
	// one key scan per command, never carried between commands
	resetKeyScanCache()
	// explain the tool up front in help output
	longDesc := `Punchlist is a markdown-first task ticket system. Each task is a single markdown file
with yaml frontmatter, kept in plain folders. The result is non-proprietary,
easy to parse, and aligned with the markdown philosophy. It works great with
Obsidian and any text-first workflow.

Conversational grammar for tasks:
  pin STATE "task title" [pri:n] [by:date] [tags:{a,b}]

State and modifiers are optional. If you omit state, it defaults to TODO.
Priority and dates are always optional.

Examples:
  pin "write outline"
  pin todo "draft messaging brief" pri:1
  pin done "shipped quick fix for onboarding typo"
  pin todo "send pr draft" by:2026-01-15
  pin todo "ship notes" by:tomorrow
  pin todo "review plan" by:friday
  pin todo ../work "queue follow-up"
  pin begun "triage the backlog"
  pin block "waiting on vendor response"

List and modify tasks:
  pin ls
  pin ls ../work
  pin ls todo --tag launch
  pin search exagrid
  pin due 12 "next tuesday"
  pin note 12 "ask for feedback from legal"
  pin tag 12 15 "today, blocked"
  pin edit 12
  pin del 12
  pin compact

States, aliases, and browse hotkeys are configured in .punchlist/config.yaml (single-word tokens).
Config highlights: edit_goyo enables +Goyo for vim/nvim; browse_margin widens browse gutters.

Zsh cwd hook snippet (optional, for prompt or env):
  autoload -U add-zsh-hook
  _pin_set_root() {
    local dir="$PWD"
    while [[ "$dir" != "/" ]]; do
      if [[ -d "$dir/.punchlist" ]]; then
        export PUNCHLIST_ROOT="$dir"
        return
      fi
      dir="${dir:h}"
    done
    unset PUNCHLIST_ROOT
  }
  add-zsh-hook chpwd _pin_set_root
  _pin_set_root`

	cmd := &cobra.Command{
		Use:               "pin",
		Aliases:           []string{"punchlist"},
		Short:             "A text-native, AI-friendly task and ticket system.",
		Long:              longDesc,
		ValidArgsFunction: rootArgCompletion,
		Version:           Version,
		// cobra's own "Error:" line quotes the argument it rejects, which may
		// be a credential someone pasted; Execute prints the error masked.
		// And a usage dump after a bad value buries the one line that says
		// what was wrong.
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	cmd.SetVersionTemplate("pin {{.Version}}\n")
	cmd.PersistentPreRunE = acquireCommandWriteLock
	cmd.PersistentPostRun = releaseCommandWriteLock

	cmd.AddCommand(newBlockCmd())
	cmd.AddCommand(newBrowseCmd())
	cmd.AddCommand(newCompactCmd())
	cmd.AddCommand(newConfirmCmd())
	cmd.AddCommand(newConfigCmd())
	cmd.AddCommand(newDeleteCmd())
	cmd.AddCommand(newDoctorCmd())
	cmd.AddCommand(newRenumberCmd())
	cmd.AddCommand(newVersionCmd())
	cmd.AddCommand(newMergeFileCmd())
	cmd.AddCommand(newResolveCmd())
	cmd.AddCommand(newTrailersCmd())
	cmd.AddCommand(newAssignCmd())
	cmd.AddCommand(newLogCmd())
	cmd.AddCommand(newEventsCmd())
	cmd.AddCommand(newNextCmd())
	cmd.AddCommand(newStaleCmd())
	cmd.AddCommand(newReaffirmCmd())
	cmd.AddCommand(newCloseMergedCmd())
	cmd.AddCommand(newDeferCmd())
	cmd.AddCommand(newNotDoCmd())
	cmd.AddCommand(newDoneCmd())
	cmd.AddCommand(newDueCmd())
	cmd.AddCommand(newEditCmd())
	cmd.AddCommand(newInitCmd())
	cmd.AddCommand(newLsCmd())
	cmd.AddCommand(newNoteCmd())
	cmd.AddCommand(newPriCmd())
	cmd.AddCommand(newSearchCmd())
	cmd.AddCommand(newShowCmd())
	cmd.AddCommand(newStartCmd())
	cmd.AddCommand(newTodoCmd())
	cmd.AddCommand(newTagCmd())
	cmd.AddCommand(newMetaCmd())
	cmd.AddCommand(newAcceptanceCmd())
	cmd.AddCommand(newCheckCmd())
	cmd.AddCommand(newSectionCmd())
	cmd.AddCommand(newProblemCmd())
	cmd.AddCommand(newApproachCmd())
	cmd.AddCommand(newDepsCmd())
	cmd.AddCommand(newKeysCmd())
	cmd.AddCommand(newShareCmd())
	cmd.AddCommand(newPrivateCmd())
	cmd.AddCommand(newHooksCmd())
	cmd.AddCommand(newTriageCmd())
	cmd.AddCommand(newSetCmd())
	cmd.AddCommand(newRetitleCmd())
	cmd.AddCommand(newMergeableCmd())
	cmd.AddCommand(newProposeCmd())
	cmd.AddCommand(newDupeCmd())
	cmd.AddCommand(newComponentCmd())
	cmd.AddCommand(newComponentsCmd())
	cmd.AddCommand(newFixedCmd())
	cmd.AddCommand(newVerifiedCmd())
	cmd.AddCommand(newReopenCmd())
	cmd.AddCommand(newMilestoneCmd())
	cmd.AddCommand(newMilestonesCmd())

	// keep completion available but hidden from help
	cmd.CompletionOptions.HiddenDefaultCmd = true
	cmd.InitDefaultCompletionCmd()

	return cmd
}

// execute the cli, supporting implicit task creation
func Execute() {
	// build the root command tree
	root := NewRootCmd()
	args := os.Args[1:]
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") && !isSubcommand(root, args[0]) && !isCobraCompletionCmd(args[0]) {
		if len(args) > 1 {
			if ids, err := parseTaskIDs(args[1:]); err == nil {
				stateCatalog, err := loadStateCatalog()
				if err != nil {
					die(codeError, fmt.Sprintf("Error loading state config: %v\n", err))
				}
				// pin#42: `pin <word> <ids>` is a state change ONLY when <word> is a KNOWN
				// state token. An unknown word (e.g. `pin get 486`) must NOT be minted into
				// an arbitrary state and applied — that silently moved real tasks into a bogus
				// "GET" state. Refuse loudly and suggest the likely intent instead.
				canonical, known := stateCatalog.Resolve(args[0])
				if !known {
					die(codeUsage, unknownStateMessage(args[0], args[1:], stateCatalog))
				}
				newState := task.State(canonical)
				rootDir, err := config.FindPunchlistRoot()
				if err != nil {
					die(errorCode(err), fmt.Sprintf("Error resolving punchlist scope: %v\n", err))
				}
				// closing through a scope's own spelling (`pin Notdo 3`) keeps the
				// rule `pin notdo` keeps: a not-done close says why (review
				// 2026-12-05). A reason cannot ride on this path, so it points
				// at the command that takes one.
				if role := stateRole(stateCatalog, newState); role == "NOTDO" && stateResolution(stateCatalog, newState) == "" && resolutionRequired() {
					hint := fmt.Sprintf("pin notdo %s as:REASON", strings.Join(args[1:], " "))
					if newState != task.StateNotDo {
						hint = fmt.Sprintf("pin set ID --state %s --as REASON (one ticket at a time)", newState)
					}
					die(codeUsage, fmt.Sprintf("Say why it is not being done: %s, where REASON is one of %s\n",
						hint, strings.Join(task.ResolutionsFor(false), ", ")))
				}
				if err := withProjectWriteLock(rootDir, func() error {
					updateTaskState(ids, newState)
					return nil
				}); err != nil {
					die(errorCode(err), fmt.Sprintf("Error updating tasks: %v\n", err))
				}
				exitIfFailed()
				return
			}
		}
		// `pin help [command]` is cobra's, which only registers it on Execute
		if strings.EqualFold(args[0], "help") {
			os.Args[1] = "help"
			if err := root.Execute(); err != nil {
				os.Exit(1)
			}
			return
		}
		// One bare word is far more often a mistyped command than a title
		// (pins #31, #46: `pin help`, `pin statsu`, `pin lst` each made a
		// task). A title of several words, quoted, is still created.
		if len(args) == 1 && isBareWord(args[0]) {
			// a state named alone is a create with its title missing
			if catalog, err := loadStateCatalog(); err == nil {
				if _, isState := catalog.Resolve(args[0]); isState {
					die(codeUsage, fmt.Sprintf("missing title: pin %s \"what needs doing\"\n", args[0]))
				}
			}
			die(codeUsage, bareWordMessage(root, args[0]))
		}
		// treat bare args as task creation
		if err := createTaskFromArgs(args); err != nil {
			if printNotPunchlistError(err) {
				exitIfFailed()
			}
			code := errorCode(err)
			if code == codeError {
				code = codeUsage // the words could not be read as a new task
			}
			die(code, fmt.Sprintf("Whoops. There was an error while executing your CLI '%s'", err))
		}
		exitIfFailed()
		return
	}

	// run cobra command execution
	if err := root.Execute(); err != nil {
		// cobra skips PersistentPostRun when a command returns an error, so
		// the lock taken in the pre-run would be left on disk and every
		// later write would time out on it
		releaseCommandWriteLock(nil, nil)
		if printNotPunchlistError(err) {
			exitIfFailed()
		}
		// cobra refuses a bad flag or argument count before the pre-run
		code := errorCode(err)
		if !commandStarted && code == codeError {
			code = codeUsage
		}
		die(code, fmt.Sprintf("Error: %v\n", err))
	}
	// error paths inside Run funcs record failure via failf instead of
	// exiting mid-command (the write lock releases in PersistentPostRun);
	// honor that recorded status now that post-run has completed.
	exitIfFailed()
}

// check if a token matches a subcommand name or alias
func isSubcommand(root *cobra.Command, name string) bool {
	for _, cmd := range root.Commands() {
		if cmd.Name() == name || cmd.HasAlias(name) {
			return true
		}
	}
	return false
}

// isBareWord reports a single token with no space in it: `pin statsu`, not
// `pin "fix the importer"`.
func isBareWord(arg string) bool {
	arg = strings.TrimSpace(arg)
	return arg != "" && !strings.ContainsAny(arg, " \t\n")
}

// editDistance is the Levenshtein distance, with a swap of two neighbours
// counted as one step: the commonest typo.
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	d := make([][]int, len(ra)+1)
	for i := range d {
		d[i] = make([]int, len(rb)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(ra); i++ {
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(ra)][len(rb)]
}

// bareWordMessage is the refusal for `pin <word>` where word is no command:
// what was probably meant, and how to make a task with that title anyway.
func bareWordMessage(root *cobra.Command, word string) string {
	lower := strings.ToLower(word)
	best, bestDist := "", 3
	// what people type from habit, for commands pin calls something else
	if other, ok := map[string]string{"delete": "del", "rm": "del", "remove": "del", "list": "ls", "add": "todo", "new": "todo", "status": "ls", "stat": "ls", "get": "show", "view": "show", "cat": "show", "close": "done", "finish": "done", "open": "todo", "claim": "begun", "rename": "retitle", "title": "retitle"}[lower]; ok {
		best, bestDist = other, 0
	}
	type named struct {
		name    string
		aliases []string
		hidden  bool
	}
	commands := []named{{name: "help"}}
	for _, c := range root.Commands() {
		commands = append(commands, named{c.Name(), c.Aliases, c.Hidden})
	}
	for _, c := range commands {
		if c.hidden {
			continue
		}
		for _, name := range append([]string{c.name}, c.aliases...) {
			if name != strings.ToLower(name) {
				continue // the upper-case state aliases
			}
			limit := 2
			if len(name) <= 3 || len(lower) <= 3 {
				limit = 1
			}
			if dist := editDistance(lower, name); dist <= limit && dist < bestDist {
				best, bestDist = name, dist
			}
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "pin: %q is not a command, and no task was created.\n", word)
	if best != "" {
		fmt.Fprintf(&b, "  Did you mean:  pin %s\n", best)
	}
	fmt.Fprintf(&b, "  For the commands:  pin --help\n")
	// `pin todo WORD` makes the one-word task, unless WORD would be read as
	// a ticket (a number, a key) or as another scope's path
	_, refErr := resolveTaskRefExact(word)
	switch {
	case refErr == nil:
		fmt.Fprintf(&b, "  If you meant that ticket:  pin show %s\n", word)
	case isPathToken(word):
		fmt.Fprintf(&b, "  If you meant the scope in that folder:  pin ls %s\n", word)
	default:
		fmt.Fprintf(&b, "  To create a task with that one-word title:  pin todo %s\n", word)
	}
	return b.String()
}

// ignore cobra completion shim commands during implicit creation
func isCobraCompletionCmd(name string) bool {
	return name == "__complete" || name == "__completeNoDesc"
}

// unknownStateMessage builds the pin#42 refusal shown when `pin <word> <ids>` names
// a word that is NOT a known state token. It never mutates tasks — it explains why
// and points at the likely intent (a read verb like `get`/`show` almost always meant
// `pin show`), then lists the valid state tokens.
func unknownStateMessage(token string, idArgs []string, catalog *config.StateCatalog) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Refusing: %q is not a known state, so it will not be applied to task(s) %s.\n",
		token, strings.Join(idArgs, " "))
	// A read-ish verb almost certainly meant `pin show`.
	switch strings.ToLower(strings.TrimSpace(token)) {
	case "get", "show", "view", "see", "info", "read", "open", "cat", "inspect":
		fmt.Fprintf(&b, "  Did you mean:  pin show %s\n", strings.Join(idArgs, " "))
	}
	if states := stateTokenList(catalog); states != "" {
		fmt.Fprintf(&b, "  Valid states:  %s\n", states)
	}
	fmt.Fprintf(&b, "  To create a task with this title instead:  pin todo %q\n",
		strings.Join(append([]string{token}, idArgs...), " "))
	return b.String()
}

// stateTokenList returns the canonical state names (lowercased) in display order,
// for the unknown-state error's "Valid states" line.
func stateTokenList(catalog *config.StateCatalog) string {
	if catalog == nil {
		return ""
	}
	parts := []string{}
	for _, st := range catalog.SortStates() {
		parts = append(parts, strings.ToLower(st.Name))
	}
	return strings.Join(parts, ", ")
}
