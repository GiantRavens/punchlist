package cmd

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"punchlist/config"
	"punchlist/task"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

const stateSeparatorLine = "----------------------------------------"

// create the ls command
func newLsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ls [state]",
		Short: "List tasks",
		Long: "List tasks, optionally filtering by state, priority, and tags.\n\n" +
			"With no state named, closed tickets (DONE, NOTDO, DUPLICATE and the like) and parked (DEFER)\n" +
			"ones are left out, and the last lines say how many. `pin ls all` or --all lists everything,\n" +
			"`pin ls done` lists one state, and --json always returns every ticket.",
		ValidArgsFunction: stateArgCompletion,
		Run: func(cmd *cobra.Command, args []string) {
			stateCatalog, err := loadStateCatalog()
			if err != nil {
				failf("Error loading state config: %v\n", err)
				return
			}
			// read filter and sort flags
			lsPriority, _ := cmd.Flags().GetInt("pri")
			lsTags, _ := cmd.Flags().GetStringSlice("tag")
			lsOrder, _ := cmd.Flags().GetString("order")
			lsReverse, _ := cmd.Flags().GetBool("reverse")
			lsByPriority, _ := cmd.Flags().GetBool("by-priority")
			lsByDate, _ := cmd.Flags().GetBool("by-date")
			lsByDateReverse, _ := cmd.Flags().GetBool("by-date-reverse")
			lsState, _ := cmd.Flags().GetString("state")
			lsStatus, _ := cmd.Flags().GetString("status")
			jsonOutput, _ := cmd.Flags().GetBool("json")
			lsReady, _ := cmd.Flags().GetBool("ready")
			lsPrivate, _ := cmd.Flags().GetBool("private")
			lsShared, _ := cmd.Flags().GetBool("shared")
			lsAssignee, _ := cmd.Flags().GetString("assignee")
			lsMine, _ := cmd.Flags().GetBool("mine")
			lsUnassigned, _ := cmd.Flags().GetBool("unassigned")
			lsUnscreened, _ := cmd.Flags().GetBool("unscreened")
			lsMilestone, _ := cmd.Flags().GetString("milestone")
			lsToVerify, _ := cmd.Flags().GetBool("to-verify")
			lsComponent, _ := cmd.Flags().GetString("component")
			lsOriginator, _ := cmd.Flags().GetString("originator")
			if lsUnscreened && lsPriority != 0 {
				failf("--unscreened and --pri cannot both be given: an unscreened ticket has no priority\n")
				return
			}
			if lsMine {
				if lsAssignee != "" {
					failf("--mine and --assignee cannot both be given\n")
					return
				}
				lsAssignee = actorName(currentActor())
				if lsAssignee == "" {
					failf("--mine needs a name, and yours is empty (PIN_ACTOR=%q)\n", os.Getenv("PIN_ACTOR"))
					return
				}
			} else if cmd.Flags().Changed("assignee") && strings.TrimSpace(strings.TrimPrefix(lsAssignee, "@")) == "" {
				failf("--assignee needs a name; use --unassigned for tickets nobody holds\n")
				return
			}
			if lsUnassigned && lsAssignee != "" {
				failf("--unassigned cannot be combined with --assignee or --mine\n")
				return
			}
			if lsPrivate && lsShared {
				failf("--private and --shared cannot both be given\n")
				return
			}
			lsChunk, _ := cmd.Flags().GetInt("chunk")
			lsPage, _ := cmd.Flags().GetInt("page")
			lsLimit, _ := cmd.Flags().GetInt("limit")

			if lsLimit < 0 {
				failf("Error: --limit must be >= 0\n")
				return
			}
			if lsChunk < 0 {
				failf("Error: --chunk must be >= 0\n")
				return
			}
			if lsLimit > 0 && lsChunk > 0 && lsLimit != lsChunk {
				failf("Error: --limit and --chunk both set with different values (use one)\n")
				return
			}
			if lsChunk == 0 && lsLimit > 0 {
				lsChunk = lsLimit
			}
			if lsPage < 1 {
				failf("Error: --page must be >= 1\n")
				return
			}
			if lsChunk == 0 && lsPage > 1 {
				failf("Error: --page requires --limit or --chunk\n")
				return
			}
			orderSelectionCount := 0
			if lsByPriority {
				orderSelectionCount++
			}
			if lsByDate {
				orderSelectionCount++
			}
			if lsByDateReverse {
				orderSelectionCount++
			}
			if orderSelectionCount > 1 {
				failf("Error: use only one of --by-priority, --by-date, or --by-date-reverse\n")
				return
			}
			if lsByPriority {
				lsOrder = "priority"
			}
			if lsByDate {
				lsOrder = "date"
			}
			if lsByDateReverse {
				lsOrder = "date"
				lsReverse = true
			}

			targetPath, remainingArgs := extractTargetPath(args)

			// scan tasks directory
			var tasksPath string
			if targetPath != "" {
				root, err := punchlistRootFromPath(targetPath)
				if err != nil {
					if printNotPunchlistError(err) {
						return
					}
					failf("Error locating tasks: %v\n", err)
					return
				}
				tasksPath = filepath.Join(root, "tasks")
			} else {
				tasksPath, err = tasksDir()
				if err != nil {
					if printNotPunchlistError(err) {
						return
					}
					failf("Error locating tasks: %v\n", err)
					return
				}
			}
			if _, err := os.Stat(tasksPath); os.IsNotExist(err) {
				fmt.Println("No tasks found.")
				return
			}

			// parse optional state filter
			stateToken := lsState
			if stateToken == "" {
				stateToken = lsStatus
			} else if lsStatus != "" && !strings.EqualFold(lsState, lsStatus) {
				failf("Error: state provided twice (use either --state or --status)\n")
				return
			}
			if stateToken != "" && len(remainingArgs) > 0 {
				if !strings.EqualFold(stateToken, remainingArgs[0]) {
					failf("Error: state provided twice (use either --state or positional state)\n")
					return
				}
			}
			if stateToken == "" && len(remainingArgs) > 0 {
				stateToken = remainingArgs[0]
			}
			filterToken := strings.TrimSpace(stateToken)
			// "pin ls all" is the same as --all, unless the scope has a
			// state of that name
			showAll, _ := cmd.Flags().GetBool("all")
			if strings.EqualFold(filterToken, "all") {
				if _, isState := stateCatalog.Resolve(filterToken); !isState {
					filterToken, showAll = "", true
				}
			}

			// load tasks and apply filters
			var tasks []*task.Task

			err = filepath.WalkDir(tasksPath, func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if !d.IsDir() && strings.HasSuffix(d.Name(), ".md") && !shadowedByPrivate(tasksPath, path) {
					t, err := loadTask(path)
					if err != nil {
						fmt.Fprintf(os.Stderr, "Error parsing task file %s: %v\n", path, err)
						return nil // continue walking
					}

					if filterToken != "" && !compareState(stateCatalog, t.State, filterToken) {
						return nil
					}
					if lsPriority != 0 && t.Priority != lsPriority {
						return nil
					}

					if len(lsTags) > 0 {
						tagMatch := false
						for _, tag := range lsTags {
							for _, taskTag := range t.Tags {
								if tag == taskTag {
									tagMatch = true
									break
								}
							}
							if tagMatch {
								break
							}
						}
						if !tagMatch {
							return nil
						}
					}

					tasks = append(tasks, t)
				}
				return nil
			})

			if err != nil {
				failf("Error listing tasks: %v\n", err)
				return
			}

			if lsAssignee != "" || lsUnassigned {
				var kept []*task.Task
				for _, t := range tasks {
					if (lsUnassigned && t.Assignee == "") || (lsAssignee != "" && assigneeMatches(t.Assignee, lsAssignee)) {
						kept = append(kept, t)
					}
				}
				tasks = kept
			}

			// in a sharing scope, tickets under tasks/private are marked and
			// can be filtered; elsewhere there is no such distinction
			visibility := scopeVisibility()
			privateNoted := map[string]bool{}
			if root, rootErr := punchlistRoot(); rootErr == nil && visibility != nil {
				privateNoted = privateNoteKeys(root)
			}
			if lsPrivate || lsShared {
				if visibility == nil {
					failf("--private and --shared need a sharing scope; run `pin share --init` first\n")
					return
				}
				want := visibilityShared
				if lsPrivate {
					want = visibilityPrivate
				}
				var kept []*task.Task
				for _, t := range tasks {
					if visibility(t.Path) == want {
						kept = append(kept, t)
					}
				}
				tasks = kept
			}

			if lsToVerify || lsOriginator != "" {
				me := currentActor()
				var kept []*task.Task
				for _, t := range tasks {
					if lsToVerify && !toVerify(t, me) {
						continue
					}
					if lsOriginator != "" && !assigneeMatches(t.Originator, strings.TrimPrefix(lsOriginator, "@")) {
						continue
					}
					kept = append(kept, t)
				}
				tasks = kept
			}
			if cmd.Flags().Changed("component") {
				want := strings.Trim(strings.TrimSpace(lsComponent), "/")
				var kept []*task.Task
				for _, t := range tasks {
					if (strings.EqualFold(want, "none") && t.Component == "") || (t.Component != "" && inComponent(t.Component, want)) {
						kept = append(kept, t)
					}
				}
				tasks = kept
			}
			if cmd.Flags().Changed("milestone") {
				want := strings.TrimSpace(lsMilestone)
				if strings.EqualFold(want, "none") {
					want = ""
				}
				var kept []*task.Task
				for _, t := range tasks {
					if strings.EqualFold(t.Milestone, want) {
						kept = append(kept, t)
					}
				}
				tasks = kept
			}

			// unscreened: waiting for work, and nobody has said how much it matters
			if lsUnscreened {
				var kept []*task.Task
				for _, t := range tasks {
					if isUnscreened(stateCatalog, t) {
						kept = append(kept, t)
					}
				}
				tasks = kept
			}

			// filter to tasks whose dependencies are all DONE
			if lsReady {
				taskMap := buildTaskMap(tasksPath)
				var ready []*task.Task
				for _, t := range tasks {
					// a ticket nobody has accepted is not ready, whatever
					// its dependencies say (pin #63)
					if stateRole(stateCatalog, t.State) == "PROPOSED" {
						continue
					}
					if isTaskReady(t, taskMap, stateCatalog) {
						ready = append(ready, t)
					}
				}
				tasks = ready
			}

			// The default view leaves out closed and parked (DEFER) tickets
			// and says how many, so nothing drops out of sight (pin #9,
			// pin #44). Naming a state, --all or --json shows them: a
			// program reading the list needs all of it.
			closed, parked := 0, 0
			if filterToken == "" && !showAll && !jsonOutput {
				showDeferred, _ := cmd.Flags().GetBool("deferred")
				var kept []*task.Task
				for _, t := range tasks {
					switch stateRole(stateCatalog, t.State) {
					case "DONE", "NOTDO":
						closed++
						continue
					case "DEFER":
						if !showDeferred {
							parked++
							continue
						}
					}
					kept = append(kept, t)
				}
				tasks = kept
			}
			reportHidden := func() {
				if closed > 0 {
					fmt.Printf("%d closed not shown (pin ls --all)\n", closed)
				}
				if parked > 0 {
					fmt.Printf("%d deferred not shown (pin ls --deferred)\n", parked)
				}
			}

			if len(tasks) == 0 {
				fmt.Println("No matches found.")
				reportHidden()
				return
			}

			// order results
			sortTasks(tasks, lsOrder, lsReverse, stateCatalog)
			tasks = paginateTasks(tasks, lsChunk, lsPage)

			if len(tasks) == 0 {
				fmt.Println("No matches found.")
				return
			}

			if jsonOutput {
				if err := marshalTaskList(tasks); err != nil {
					failf("Error encoding JSON: %v\n", err)
				}
				return
			}

			// print aligned ids
			idWidth := maxIDWidth(tasks)
			configWidth := loadIDWidth()
			if configWidth > idWidth {
				idWidth = configWidth
			}
			titleMaxLen := loadLsTitleMaxLen()
			shouldGroupByState := filterToken == "" &&
				lsPriority == 0 &&
				len(lsTags) == 0 &&
				strings.ToLower(strings.TrimSpace(lsOrder)) != "id"
			var lastState string
			for _, t := range tasks {
				displayState := canonicalizeState(stateCatalog, t.State)
				if shouldGroupByState && lastState != "" && displayState != lastState {
					fmt.Println(stateSeparatorLine)
				}
				displayTitle := truncateWithEllipsis(t.Title, titleMaxLen)
				lineParts := []string{
					fmt.Sprintf("%*d", idWidth, t.ID),
					displayState,
					displayTitle,
				}
				if t.Priority > 0 {
					lineParts = append(lineParts, task.PriorityLabel(t.Priority))
				}
				if t.Milestone != "" {
					lineParts = append(lineParts, "ms:"+t.Milestone)
				}
				if t.Due != nil {
					lineParts = append(lineParts, fmt.Sprintf("due:%s", formatDueDate(t.Due)))
				}
				if len(t.Tags) > 0 {
					lineParts = append(lineParts, fmt.Sprintf("{%s}", strings.Join(t.Tags, ",")))
				}
				if t.Assignee != "" {
					lineParts = append(lineParts, "@"+t.Assignee)
				}
				if visibility != nil && visibility(t.Path) == visibilityPrivate {
					lineParts = append(lineParts, "[private]")
				}
				if t.Key != "" && privateNoted[strings.ToLower(t.Key)] {
					lineParts = append(lineParts, "[+private notes]")
				}
				fmt.Printf("%s\n", stripControl(strings.Join(lineParts, " ")))
				lastState = displayState
			}
			reportHidden()
		},
	}

	cmd.Flags().Int("pri", 0, "Filter by priority (1 is P1)")
	cmd.Flags().Bool("to-verify", false, "Show tickets waiting for you to check: in VERIFY, done by someone else, filed by you or by nobody on record")
	cmd.Flags().String("originator", "", "Show only tickets filed by this person (a name matches name@anyhost)")
	cmd.Flags().String("component", "", "Show only tickets in this component or below it (none: tickets with no component)")
	cmd.Flags().String("milestone", "", "Show only tickets with this milestone (none: tickets with no milestone)")
	cmd.Flags().Bool("unscreened", false, "Show only open tickets with no priority: nobody has decided how much they matter")
	cmd.Flags().Bool("private", false, "Show only tickets in tasks/private (sharing scopes)")
	cmd.Flags().Bool("shared", false, "Show only tickets that travel with the repo (sharing scopes)")
	cmd.Flags().String("assignee", "", "Show only tickets assigned to this person (a name matches name@anyhost)")
	cmd.Flags().Bool("mine", false, "Show only tickets assigned to you, on any of your machines")
	cmd.Flags().Bool("unassigned", false, "Show only tickets nobody has claimed")
	cmd.Flags().StringSlice("tag", []string{}, "Filter by tag (can be used multiple times)")
	cmd.Flags().String("state", "", "Filter by state")
	cmd.Flags().String("status", "", "Alias for --state")
	cmd.Flags().String("order", "state", "Order by state, id, priority, or date")
	cmd.Flags().Bool("reverse", false, "Reverse sort order")
	cmd.Flags().Bool("by-priority", false, "Sort by priority (lowest number first)")
	cmd.Flags().Bool("by-date", false, "Sort by updated date (oldest first)")
	cmd.Flags().Bool("by-date-reverse", false, "Sort by updated date (newest first)")
	cmd.Flags().Int("limit", 0, "Limit output to N tasks (0 means all)")
	cmd.Flags().Int("chunk", 0, "Alias for --limit")
	cmd.Flags().Int("page", 1, "1-based page number when using --limit")
	cmd.Flags().Bool("json", false, "Output as JSON")
	cmd.Flags().Bool("deferred", false, "Include parked (DEFER) tickets, which the default listing leaves out")
	cmd.Flags().Bool("all", false, "List every ticket, closed and parked ones included")
	cmd.Flags().Bool("ready", false, "Show only tasks whose dependencies are all done")

	return cmd
}

// render due dates consistently
func formatDueDate(t *time.Time) string {
	if t == nil {
		return "n/a"
	}
	return t.Format("2006-01-02")
}

// sort tasks by the requested ordering
func sortTasks(tasks []*task.Task, order string, reverse bool, catalog *config.StateCatalog) {
	order = strings.ToLower(strings.TrimSpace(order))
	// Ties are broken oldest first. A shared number already is creation
	// order. A local number is the order this checkout first saw the task,
	// so a ticket that arrived by a pull would sort after newer ones: where
	// any task is numbered locally, break ties by created_at, then key.
	byAge := false
	for _, t := range tasks {
		if t.LocalNumber {
			byAge = true
			break
		}
	}
	switch order {
	case "id":
		sort.Slice(tasks, func(i, j int) bool {
			if reverse {
				return tasks[i].ID > tasks[j].ID
			}
			return tasks[i].ID < tasks[j].ID
		})
	case "priority":
		sort.Slice(tasks, func(i, j int) bool {
			pi := tasks[i].Priority
			pj := tasks[j].Priority
			if pi == pj {
				return olderFirst(tasks[i], tasks[j], byAge) != reverse
			}
			if reverse {
				return pi > pj
			}
			return pi < pj
		})
	case "date", "updated", "updated_at":
		sort.Slice(tasks, func(i, j int) bool {
			ti := tasks[i].UpdatedAt
			tj := tasks[j].UpdatedAt
			if ti.Equal(tj) {
				return olderFirst(tasks[i], tasks[j], byAge) != reverse
			}
			if reverse {
				return ti.After(tj)
			}
			return ti.Before(tj)
		})
	default:
		orderIndex := buildStateOrderIndex(catalog, tasks)
		sort.Slice(tasks, func(i, j int) bool {
			stateA := canonicalizeState(catalog, tasks[i].State)
			stateB := canonicalizeState(catalog, tasks[j].State)
			ai, _ := orderIndexForState(orderIndex, stateA)
			aj, _ := orderIndexForState(orderIndex, stateB)
			if ai == aj {
				return olderFirst(tasks[i], tasks[j], byAge) != reverse
			}
			if reverse {
				return ai > aj
			}
			return ai < aj
		})
	}
}

func paginateTasks(tasks []*task.Task, chunk, page int) []*task.Task {
	if chunk <= 0 {
		return tasks
	}
	if page < 1 {
		page = 1
	}
	start := (page - 1) * chunk
	if start >= len(tasks) {
		return []*task.Task{}
	}
	end := start + chunk
	if end > len(tasks) {
		end = len(tasks)
	}
	return tasks[start:end]
}

// read id width from config
func loadIDWidth() int {
	cfg, err := config.LoadConfig()
	if err != nil || cfg.IDWidth <= 0 {
		return config.DefaultIDWidth()
	}
	return cfg.IDWidth
}

// calculate width for right-aligned id output
func maxIDWidth(tasks []*task.Task) int {
	width := 1
	for _, t := range tasks {
		digits := len(fmt.Sprintf("%d", t.ID))
		if digits > width {
			width = digits
		}
	}
	return width
}

// olderFirst is the tie-break for listings: by number, or (byAge) by
// created_at, then key, then number.
func olderFirst(a, b *task.Task, byAge bool) bool {
	if byAge {
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		if a.Key != b.Key {
			return a.Key < b.Key
		}
	}
	return a.ID < b.ID
}
