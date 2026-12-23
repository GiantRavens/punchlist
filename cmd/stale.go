package cmd

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"punchlist/task"

	"github.com/spf13/cobra"
)

// `pin stale` (pin #9): which open tickets have sat without a state change.
//
// The tool computes; it never decides. What to do about a stale ticket
// (confirm, defer, close) is policy for the sweep that reads this output.
// Age runs from the ticket's last state change in its log, or from its
// creation when it has never changed state. Two classes are reported apart
// because they want a person, not a sweep: a ticket past its due date, and a
// ticket tagged captain. A ticket tagged horizon is exempt.

type staleItem struct {
	ID       int        `json:"id"`
	Key      string     `json:"key,omitempty"`
	Title    string     `json:"title"`
	State    task.State `json:"state"`
	Since    time.Time  `json:"since"`
	AgeDays  int        `json:"age_days"`
	Limit    int        `json:"limit_days"`
	Escalate []string   `json:"escalate,omitempty"` // "due-passed", "captain"
	// Reaffirmed counts `pin reaffirm` since the last state change: a
	// ticket kept again and again without moving is a signal of its own.
	Reaffirmed int `json:"reaffirmed,omitempty"`
}

// reaffirmLine opens the log line `pin reaffirm` writes.
const reaffirmLine = "Reaffirmed as still wanted"

type staleReply struct {
	Stale    []staleItem `json:"stale"`
	Deferred int         `json:"deferred"`
}

// lastStateChange is when the ticket last moved or was reaffirmed, and how
// often it has been reaffirmed since it last moved.
func lastStateChange(t *task.Task) (since time.Time, reaffirmed int) {
	since = t.CreatedAt
	moved := t.CreatedAt
	var kept []time.Time
	for _, e := range entriesOf(t.Body) {
		if e.note {
			continue
		}
		text := entryStamp.ReplaceAllString(e.text, "")
		if _, rest := logLineActor(text); strings.HasPrefix(rest, reaffirmLine) {
			kept = append(kept, e.at)
		} else if kind, _, _ := classify(text); kind == "state" && e.at.After(moved) {
			moved = e.at
		}
	}
	since = moved
	for _, at := range kept {
		if at.Before(moved) {
			continue
		}
		reaffirmed++
		if at.After(since) {
			since = at
		}
	}
	return since, reaffirmed
}

func staleHasTag(t *task.Task, tag string) bool {
	for _, x := range t.Tags {
		if x == tag {
			return true
		}
	}
	return false
}

// staleTickets applies the limits (days per state) to open tickets.
func staleTickets(tickets []*task.Task, limits map[task.State]int, now time.Time) staleReply {
	reply := staleReply{Stale: []staleItem{}}
	for _, t := range tickets {
		if t.State == task.StateDefer {
			reply.Deferred++
			continue
		}
		limit, open := limits[t.State]
		if !open || staleHasTag(t, "horizon") {
			continue
		}
		since, reaffirmed := lastStateChange(t)
		age := int(now.Sub(since).Hours() / 24)
		var esc []string
		if t.Due != nil && t.Due.Before(now.Add(-24*time.Hour)) {
			esc = append(esc, "due-passed")
		}
		if staleHasTag(t, "captain") {
			esc = append(esc, "captain")
		}
		if age < limit {
			continue
		}
		reply.Stale = append(reply.Stale, staleItem{ID: t.ID, Key: t.Key, Title: t.Title, State: t.State, Since: since, AgeDays: age, Limit: limit, Escalate: esc, Reaffirmed: reaffirmed})
	}
	sort.SliceStable(reply.Stale, func(i, j int) bool {
		a, b := reply.Stale[i], reply.Stale[j]
		if (len(a.Escalate) > 0) != (len(b.Escalate) > 0) {
			return len(a.Escalate) > 0
		}
		return a.AgeDays > b.AgeDays
	})
	return reply
}

// reaffirm records that someone looked at an open ticket and still wants it,
// without changing its state.
func reaffirm(root string, ids []int, reason string) error {
	return withProjectWriteLock(root, func() error {
		for _, id := range ids {
			path, err := findTaskFile(id)
			if err != nil {
				return err
			}
			t, err := loadTask(path)
			if err != nil {
				return err
			}
			if t.ParsedLeniently {
				return fmt.Errorf("task %d has frontmatter that is not valid YAML; rewriting it would drop lists. Repair it first (`pin doctor` says how)", id)
			}
			if role := stateRoleOf(t.State); role == "DONE" || role == "NOTDO" {
				return fmt.Errorf("task %d is closed; `pin reopen %d \"why\"` if it is wanted again", id, id)
			}
			line := reaffirmLine
			if reason != "" {
				line += ": " + reason
			}
			addLog(t, line)
			if err := t.Write(path); err != nil {
				return err
			}
			fmt.Printf("Task %d: reaffirmed.\n", id)
		}
		return nil
	})
}

func newReaffirmCmd() *cobra.Command {
	var reason string
	cmd := &cobra.Command{
		Use:   "reaffirm ID...",
		Short: "Record that an open ticket is still wanted, which restarts its stale clock",
		Long: "Writes a dated line to each ticket's log without changing its state. `pin stale` ages the ticket\n" +
			"from that line and shows how often it has been reaffirmed since it last moved.",
		Args: cobra.MinimumNArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			ids, err := parseTaskIDs(args)
			if err != nil {
				failf("Invalid task IDs: %v\n", err)
				return
			}
			root, err := punchlistRoot()
			if err != nil {
				if printNotPunchlistError(err) {
					return
				}
				failf("Error: %v\n", err)
				return
			}
			if err := reaffirm(root, ids, strings.Join(strings.Fields(reason), " ")); err != nil {
				failf("Error: %v\n", err)
			}
		},
	}
	cmd.Flags().StringVarP(&reason, "message", "m", "", "why it is still wanted")
	return cmd
}

func newStaleCmd() *cobra.Command {
	var jsonOut bool
	var begunDays, todoDays int
	cmd := &cobra.Command{
		Use:   "stale",
		Short: "List open tickets with no state change for too long (never changes anything)",
		Long: "Lists TODO and BEGUN tickets whose last state change is older than a limit: 14 days for BEGUN,\n" +
			"60 for TODO (--begun-days, --todo-days). Age runs from the last state change or `pin reaffirm`,\n" +
			"or from its creation. A ticket past its due date, or tagged captain, is marked as an escalation:\n" +
			"it wants a person. A ticket tagged horizon is never stale. Parked (DEFER) tickets are counted,\n" +
			"not listed. pin only reports; what to do about a stale ticket is for the caller to decide.",
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			root, err := punchlistRoot()
			if err != nil {
				if printNotPunchlistError(err) {
					return
				}
				failf("Error: %v\n", err)
				return
			}
			limits := map[task.State]int{task.StateBegun: begunDays, task.StateTodo: todoDays}
			reply := staleTickets(scopeTickets(root), limits, time.Now())
			if jsonOut {
				out, _ := json.MarshalIndent(reply, "", "  ")
				fmt.Println(string(out))
				return
			}
			for _, s := range reply.Stale {
				mark := ""
				for _, e := range s.Escalate {
					mark += " [" + e + "]"
				}
				if s.Reaffirmed > 0 {
					mark += fmt.Sprintf(" [reaffirmed %dx]", s.Reaffirmed)
				}
				fmt.Printf("%4d %-5s %3dd (limit %d)%s  %s\n", s.ID, s.State, s.AgeDays, s.Limit, mark, s.Title)
			}
			if len(reply.Stale) == 0 {
				fmt.Println("Nothing stale.")
			}
			if reply.Deferred > 0 {
				fmt.Printf("%d deferred in this scope (pin ls defer)\n", reply.Deferred)
			}
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print {stale, deferred} as JSON")
	cmd.Flags().IntVar(&begunDays, "begun-days", 14, "days without a state change before a BEGUN ticket is stale")
	cmd.Flags().IntVar(&todoDays, "todo-days", 60, "days without a state change before a TODO ticket is stale")
	return cmd
}
