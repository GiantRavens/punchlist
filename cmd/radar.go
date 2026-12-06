package cmd

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"punchlist/task"

	"github.com/spf13/cobra"
)

// Two of the ideas pin takes from Apple's Radar (design/radar-isms.md): a
// duplicate points at its original, and a milestone is a target many tickets
// share. Each is one line of frontmatter.

// taskName is how one ticket names another in a file: by key where it has
// one (a key means the same on every checkout), by number otherwise.
func taskName(t *task.Task) string {
	if t.Key != "" {
		return t.Key
	}
	return fmt.Sprint(t.ID)
}

// namesTask reports whether ref, as stored in duplicate_of, names t.
func namesTask(ref string, t *task.Task) bool {
	ref = strings.TrimSpace(ref)
	return ref != "" && (strings.EqualFold(ref, t.Key) || ref == fmt.Sprint(t.ID))
}

func loadByRef(ref string) (*task.Task, string, error) {
	id, err := resolveTaskRef(ref)
	if err != nil {
		return nil, "", err
	}
	path, err := findTaskFile(id)
	if err != nil {
		return nil, "", err
	}
	t, err := loadTask(path)
	return t, path, err
}

// duplicatesOf lists the tickets closed as duplicates of t, oldest first.
func duplicatesOf(t *task.Task) []*task.Task {
	tasksPath, err := tasksDir()
	if err != nil {
		return nil
	}
	var out []*task.Task
	for _, other := range buildTaskMap(tasksPath) {
		if other.ID != t.ID && namesTask(other.DuplicateOf, t) {
			out = append(out, other)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// newDupeCmd closes tickets as duplicates of an original.
func newDupeCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "dupe [id ...] of [original]",
		Aliases: []string{"dup", "duplicate"},
		Short:   "Close tickets as duplicates of another, which keeps the count",
		Long: "Close one or more tickets as duplicates of an original.\n\n" +
			"  pin dupe 14 of 9\n  pin dupe 14 15 16 of 9\n\n" +
			"Each closed ticket records resolution: duplicate and duplicate_of: the original.\n" +
			"`pin show 9` then lists them. Several people filing one problem is evidence that it\n" +
			"matters, so the count is kept where the original is read.\n\n" +
			"If the original is itself a duplicate, the tickets point at its original instead.",
		Args: cobra.MinimumNArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			n := len(args)
			target := duplicateState()
			// a scope made before 1.4 may spell its DUPLICATE state "dupe":
			// `pin dupe 12` with no original kept working there, so it still
			// moves the tickets to that state
			// One ticket only: `pin dupe 1 8` is far more often a forgotten
			// "of" than two duplicates of nothing (review 2026-12-06).
			if n < 3 || !strings.EqualFold(args[n-2], "of") {
				refs := args
				if n > 1 && strings.EqualFold(args[n-1], "of") {
					refs = args[:n-1]
				}
				if target != task.StateNotDo && len(refs) == 1 {
					t, _, err := loadByRef(refs[0])
					switch {
					case err != nil:
						failf("Task %q: %v\n", refs[0], err)
					case stateRoleOf(t.State) == "DONE" || stateRoleOf(t.State) == "NOTDO":
						failf("Task %d is already closed (%s). To mark another ticket as its duplicate: pin dupe OTHER of %d\n", t.ID, t.State, t.ID)
					case len(duplicatesOf(t)) > 0:
						failf("Task %d is the original of %d duplicate(s); it cannot be one itself\n", t.ID, len(duplicatesOf(t)))
					default:
						updateTaskState([]int{t.ID}, target)
					}
					return
				}
				if len(refs) == 2 {
					failf("Say which ticket is the original: pin dupe %s of %s\n", refs[0], refs[1])
					return
				}
				failf("Say which ticket is the original: pin dupe %s of ORIGINAL\n", strings.Join(refs, " "))
				return
			}
			original, _, err := loadByRef(args[n-1])
			if err != nil {
				failf("The original, %q: %v\n", args[n-1], err)
				return
			}
			// follow a chain to the ticket that is not itself a duplicate
			for hops := 0; original.DuplicateOf != ""; hops++ {
				next, _, err := loadByRef(original.DuplicateOf)
				if err != nil || hops > 20 {
					break
				}
				fmt.Printf("Task %d is itself a duplicate of %d; pointing at %d\n", original.ID, next.ID, next.ID)
				original = next
			}
			if role := stateRoleOf(original.State); role == "NOTDO" {
				fmt.Printf("Note: task %d, the original, is closed as not to be done (%s).\n", original.ID, original.State)
			}
			for _, ref := range args[:n-2] {
				t, path, err := loadByRef(ref)
				if err != nil {
					failf("Task %q: %v\n", ref, err)
					continue
				}
				if t.ID == original.ID {
					failf("Task %d cannot be a duplicate of itself\n", t.ID)
					continue
				}
				if kids := duplicatesOf(t); len(kids) > 0 {
					failf("Task %d has %d duplicate(s) of its own (first: %d). Point those at %d first, or make %d the duplicate.\n",
						t.ID, len(kids), kids[0].ID, original.ID, original.ID)
					continue
				}
				old := t.State
				if old != target {
					changeState(t, target)
					addLog(t, fmt.Sprintf("State changed from %s to %s", old, target))
				}
				t.Resolution = "duplicate"
				t.DuplicateOf = taskName(original)
				addLog(t, fmt.Sprintf("Resolved as duplicate of %s", taskName(original)))
				if err := t.Write(path); err != nil {
					failf("Error updating task %d: %v\n", t.ID, err)
					continue
				}
				fmt.Println(stripControl(fmt.Sprintf("Task %d closed as a duplicate of %d (%s)", t.ID, original.ID, original.Title)))
			}
			if c := len(duplicatesOf(original)); c > 0 {
				fmt.Printf("Task %d now has %s\n", original.ID, plural(c, "duplicate", "duplicates"))
			}
		},
	}
}

// duplicateState is where a duplicate goes: the scope's own DUPLICATE state
// if it has one, NOTDO otherwise.
func duplicateState() task.State {
	if catalog, err := loadStateCatalog(); err == nil {
		for _, token := range []string{"DUPLICATE", "DUPE"} {
			if name, ok := catalog.Resolve(token); ok && stateRole(catalog, task.State(name)) == "NOTDO" {
				return task.State(name)
			}
		}
	}
	return task.StateNotDo
}

// cleanMilestone reads a typed milestone name; none or "" clears it.
func cleanMilestone(s string) (string, error) {
	v := strings.TrimSpace(s)
	switch strings.ToLower(v) {
	case "", "none", "clear":
		return "", nil
	}
	if strings.ContainsAny(v, "\n\r:{}[],#\"'") || len(v) > 60 {
		return "", fmt.Errorf("invalid milestone %q: a short name with no quotes, colons, commas or brackets (1.5.0, 2026-q1, ibc-2027)", s)
	}
	return v, nil
}

// changeMilestone sets or clears a ticket's milestone and says what it did.
func changeMilestone(t *task.Task, milestone string) (msg string, changed bool) {
	prev := t.Milestone
	if prev == milestone {
		return "", false
	}
	t.Milestone = milestone
	switch {
	case prev == "":
		return "milestone set to " + milestone, true
	case milestone == "":
		return fmt.Sprintf("milestone cleared (was %s)", prev), true
	default:
		return fmt.Sprintf("milestone changed from %s to %s", prev, milestone), true
	}
}

// newMilestoneCmd sets or clears the milestone on tickets.
func newMilestoneCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "milestone [id ...] [name]",
		Aliases: []string{"ms"},
		Short:   "Set the milestone on one or more tasks (none clears it)",
		Long: "Set the milestone on one or more tasks.\n\n" +
			"A milestone is a target many tasks share: a version, a date or an event.\n" +
			"It answers by when, or for what. It is not a state.\n\n" +
			"  pin milestone 12 13 1.5.0\n  pin milestone 12 none\n  pin ls --milestone 1.5.0\n  pin milestones",
		Args: cobra.MinimumNArgs(2),
		Run: func(cmd *cobra.Command, args []string) {
			name, err := cleanMilestone(args[len(args)-1])
			if err != nil {
				failf("%s\n", capitalizeFirst(err.Error()))
				return
			}
			for _, ref := range args[:len(args)-1] {
				t, path, err := loadByRef(ref)
				if err != nil {
					failf("Task %q: %v\n", ref, err)
					continue
				}
				msg, changed := changeMilestone(t, name)
				if !changed {
					fmt.Printf("Task %d milestone unchanged\n", t.ID)
					continue
				}
				addLog(t, msg)
				if err := t.Write(path); err != nil {
					failf("Error updating task %d: %v\n", t.ID, err)
					continue
				}
				fmt.Println(stripControl(fmt.Sprintf("Task %d: %s", t.ID, msg)))
			}
		},
	}
}

type milestoneCount struct {
	Milestone  string `json:"milestone"`
	Open       int    `json:"open"`
	Closed     int    `json:"closed"`
	Unscreened int    `json:"unscreened"`
	Parked     int    `json:"parked"`
}

// milestoneCounts tallies a scope's tickets by milestone. Tickets with none
// are counted under "".
func milestoneCounts() ([]milestoneCount, error) {
	tasksPath, err := tasksDir()
	if err != nil {
		return nil, err
	}
	catalog, err := loadStateCatalog()
	if err != nil {
		return nil, err
	}
	by := map[string]*milestoneCount{}
	for _, t := range buildTaskMap(tasksPath) {
		c := by[t.Milestone]
		if c == nil {
			c = &milestoneCount{Milestone: t.Milestone}
			by[t.Milestone] = c
		}
		switch stateRole(catalog, t.State) {
		case "DONE", "NOTDO":
			c.Closed++
		case "TODO", "BEGUN", "BLOCKED", "PROPOSED", "VERIFY":
			c.Open++
			if isUnscreened(catalog, t) {
				c.Unscreened++
			}
		default:
			c.Parked++
		}
	}
	out := make([]milestoneCount, 0, len(by))
	for _, c := range by {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].Milestone == "") != (out[j].Milestone == "") {
			return out[j].Milestone == "" // tickets with no milestone come last
		}
		return out[i].Milestone < out[j].Milestone
	})
	return out, nil
}

// newMilestonesCmd shows each milestone with its counts.
func newMilestonesCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "milestones",
		Short: "Show each milestone with its open, closed and unscreened counts",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			counts, err := milestoneCounts()
			if err != nil {
				if printNotPunchlistError(err) {
					return
				}
				failf("Error: %v\n", err)
				return
			}
			if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
				out, _ := json.MarshalIndent(counts, "", "  ")
				fmt.Println(string(out))
				return
			}
			named := 0
			for _, c := range counts {
				if c.Milestone != "" {
					named++
				}
			}
			if named == 0 {
				fmt.Println("No task has a milestone. Set one with: pin milestone ID NAME")
				return
			}
			width := len("(none)")
			for _, c := range counts {
				if len(c.Milestone) > width {
					width = len(c.Milestone)
				}
			}
			fmt.Printf("%-*s  %5s %6s %10s  %s\n", width, "milestone", "open", "closed", "unscreened", "done")
			for _, c := range counts {
				name := c.Milestone
				if name == "" {
					name = "(none)"
				}
				pct := "-"
				if total := c.Open + c.Closed; total > 0 {
					pct = fmt.Sprintf("%d%%", 100*c.Closed/total)
				}
				fmt.Println(stripControl(fmt.Sprintf("%-*s  %5d %6d %10d  %s", width, name, c.Open, c.Closed, c.Unscreened, pct)))
			}
		},
	}
	cmd.Flags().Bool("json", false, "Print the counts as JSON")
	return cmd
}
