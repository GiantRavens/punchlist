package cmd

import (
	"encoding/json"
	"fmt"
	"sort"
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
}

type staleReply struct {
	Stale    []staleItem `json:"stale"`
	Deferred int         `json:"deferred"`
}

func lastStateChange(t *task.Task) time.Time {
	since := t.CreatedAt
	for _, e := range entriesOf(t.Body) {
		if e.note {
			continue
		}
		if kind, _, _ := classify(entryStamp.ReplaceAllString(e.text, "")); kind == "state" && e.at.After(since) {
			since = e.at
		}
	}
	return since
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
		since := lastStateChange(t)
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
		reply.Stale = append(reply.Stale, staleItem{ID: t.ID, Key: t.Key, Title: t.Title, State: t.State, Since: since, AgeDays: age, Limit: limit, Escalate: esc})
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

func newStaleCmd() *cobra.Command {
	var jsonOut bool
	var begunDays, todoDays int
	cmd := &cobra.Command{
		Use:   "stale",
		Short: "List open tickets with no state change for too long (never changes anything)",
		Long: "Lists TODO and BEGUN tickets whose last state change is older than a limit: 14 days for BEGUN,\n" +
			"60 for TODO (--begun-days, --todo-days). Age runs from the last state change in the ticket's log,\n" +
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
