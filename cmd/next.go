package cmd

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"punchlist/config"
	"punchlist/task"

	"github.com/spf13/cobra"
)

// `pin next` (pin #22): the one ticket to work on now, and why.
//
// "What should I do next" was answered outside the tool, by each agent
// prompt and script in its own words: `pin ls --ready --json | jq '.[0]'`
// takes whatever sorts first, which is not the most urgent ticket. The
// policy lives here instead, once, and every pick says what decided it.
//
// A ticket can be picked when:
//   - its state is TODO or BEGUN (anything else is finished, parked or
//     waiting on someone);
//   - every ticket it depends on is DONE;
//   - nobody else holds it (unless --any).
//
// Among those, in this order:
//   1. a ticket already in progress, before starting another;
//   2. an overdue ticket, the most overdue first;
//   3. priority, 1 first; a ticket with no priority comes after all that
//      have one;
//   4. the nearer due date;
//   5. the ticket more others are waiting on;
//   6. the older ticket.

// nextCandidate is a ticket that can be picked, with what the ranking needs.
type nextCandidate struct {
	t          *task.Task
	inProgress bool // in progress, and mine or nobody's
	held       bool // assigned to someone else (seen only with --any)
	overdue    bool
	waiting    int // open tickets that depend on it
}

// nextSkipped counts why open tickets were passed over.
type nextSkipped struct {
	Waiting  int `json:"waiting_on_dependencies"`
	Held     int `json:"assigned_to_someone_else"`
	Parked   int `json:"parked_or_blocked"`
	Filtered int `json:"filtered_out"`
}

// nextReply is the --json shape. Task is null when there is nothing to do.
type nextReply struct {
	Task *taskListView `json:"task"`
	// Reason is one sentence; Factors are its parts, most decisive first.
	Reason  string      `json:"reason"`
	Factors []string    `json:"factors"`
	Ready   int         `json:"ready"` // how many tickets could have been picked
	Skipped nextSkipped `json:"skipped"`
	// Begun is true when --begin moved the ticket to BEGUN and claimed it.
	Begun bool `json:"begun"`
}

// priorityRank orders priorities: 1 first, and none (0) after every number.
func priorityRank(p int) int {
	if p <= 0 {
		return int(^uint(0) >> 1)
	}
	return p
}

// rankNext orders candidates, best first. now decides what is overdue.
func rankNext(cands []nextCandidate) {
	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if a.inProgress != b.inProgress {
			return a.inProgress
		}
		if a.overdue != b.overdue {
			return a.overdue
		}
		if a.overdue && !a.t.Due.Equal(*b.t.Due) {
			return a.t.Due.Before(*b.t.Due)
		}
		if pa, pb := priorityRank(a.t.Priority), priorityRank(b.t.Priority); pa != pb {
			return pa < pb
		}
		if (a.t.Due != nil) != (b.t.Due != nil) {
			return a.t.Due != nil
		}
		if a.t.Due != nil && !a.t.Due.Equal(*b.t.Due) {
			return a.t.Due.Before(*b.t.Due)
		}
		if a.waiting != b.waiting {
			return a.waiting > b.waiting
		}
		if !a.t.CreatedAt.Equal(b.t.CreatedAt) {
			return a.t.CreatedAt.Before(b.t.CreatedAt)
		}
		// the key before the number: a number may be this checkout's own,
		// and two clones must make the same pick
		if a.t.Key != b.t.Key {
			return a.t.Key < b.t.Key
		}
		return a.t.ID < b.t.ID
	})
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// spanWords says how far apart two moments are, in the largest unit that fits.
func spanWords(d time.Duration) string {
	if d < 0 {
		d = -d
	}
	switch {
	case d >= 48*time.Hour:
		return plural(int(d/(24*time.Hour)), "day", "days")
	case d >= 2*time.Hour:
		return plural(int(d/time.Hour), "hour", "hours")
	default:
		return "under 2 hours"
	}
}

// isMine reports an assignee that is the caller: the same person, on any
// host, as `pin ls --mine` reads it.
func isMine(assignee, me string) bool {
	return assignee != "" && strings.EqualFold(actorName(assignee), actorName(me))
}

// pastDue reports a due date whose day is over. A due date names a day (`pin
// due` stores noon, a date typed by hand reads as midnight UTC), so a ticket
// due today is not overdue until tomorrow, wherever the reader is.
func pastDue(due *time.Time, now time.Time) bool {
	if due == nil {
		return false
	}
	y, m, d := due.Date()
	return !now.Before(time.Date(y, m, d+1, 0, 0, 0, 0, now.Location()))
}

// factorsOf says what put a candidate where it is, most decisive first.
func factorsOf(c nextCandidate, me string, now time.Time) []string {
	var f []string
	if c.inProgress {
		if c.t.Assignee == "" {
			f = append(f, "already in progress")
		} else {
			f = append(f, "already in progress and yours")
		}
	}
	if c.t.Due != nil {
		switch {
		case c.overdue:
			f = append(f, "overdue by "+spanWords(now.Sub(*c.t.Due)))
		case !c.t.Due.After(now):
			f = append(f, "due today")
		default:
			f = append(f, "due in "+spanWords(c.t.Due.Sub(now)))
		}
	}
	if c.t.Priority > 0 {
		f = append(f, "priority "+strconv.Itoa(c.t.Priority))
	} else {
		f = append(f, "no priority set")
	}
	if c.waiting > 0 {
		f = append(f, plural(c.waiting, "ticket waits", "tickets wait")+" on it")
	}
	if len(c.t.DepNumbers) > 0 {
		f = append(f, "everything it depends on is done")
	}
	if c.held {
		f = append(f, "assigned to "+c.t.Assignee)
	}
	return f
}

// pickNext chooses among the scope's tickets. tags, when given, restrict the
// pick to tickets carrying any of them; anyone lets it pick a ticket someone
// else holds; fresh passes over tickets already in progress.
func pickNext(tickets []*task.Task, catalog *config.StateCatalog, me string, tags []string, anyone, fresh bool, now time.Time) ([]nextCandidate, nextSkipped) {
	byID := map[int]*task.Task{}
	for _, t := range tickets {
		byID[t.ID] = t
	}
	open := func(t *task.Task) (actionable, inProgress bool) {
		switch stateRole(catalog, t.State) {
		case "TODO":
			return true, false
		case "BEGUN":
			return true, true
		}
		return false, false
	}
	// how many open tickets wait on each one
	// how many tickets that could themselves be worked wait on each one: a
	// deferred or blocked dependent is not held up by it
	waiting := map[int]int{}
	for _, t := range tickets {
		if actionable, _ := open(t); !actionable {
			continue
		}
		counted := map[int]bool{}
		for _, dep := range t.DepNumbers {
			if !counted[dep] {
				counted[dep] = true
				waiting[dep]++
			}
		}
	}

	var cands []nextCandidate
	var skipped nextSkipped
	for _, t := range tickets {
		if role := stateRole(catalog, t.State); role == "DONE" || role == "NOTDO" {
			continue // closed: not something passed over
		}
		actionable, inProgress := open(t)
		if !actionable {
			skipped.Parked++
			continue
		}
		if len(tags) > 0 {
			has := false
			for _, want := range tags {
				for _, tag := range t.Tags {
					if tag == want { // exact, as `pin ls --tag` matches
						has = true
					}
				}
			}
			if !has {
				skipped.Filtered++
				continue
			}
		}
		if fresh && inProgress {
			skipped.Filtered++
			continue
		}
		mine := t.Assignee == "" || isMine(t.Assignee, me)
		if !anyone && !mine {
			skipped.Held++
			continue
		}
		if !isTaskReady(t, byID, catalog) {
			skipped.Waiting++
			continue
		}
		cands = append(cands, nextCandidate{
			t: t,
			// someone else's work in progress (--any) is not mine to finish
			// first: it competes like any other ticket
			inProgress: inProgress && mine,
			held:       !mine,
			overdue:    pastDue(t.Due, now),
			waiting:    waiting[t.ID],
		})
	}
	rankNext(cands)
	return cands, skipped
}

// nothingReason explains an empty pick from what was passed over.
func nothingReason(s nextSkipped) string {
	var parts []string
	if s.Waiting > 0 {
		parts = append(parts, plural(s.Waiting, "ticket waits", "tickets wait")+" on a dependency")
	}
	if s.Held > 0 {
		parts = append(parts, plural(s.Held, "is", "are")+" assigned to someone else (--any to include)")
	}
	if s.Parked > 0 {
		parts = append(parts, plural(s.Parked, "is", "are")+" in a state other than TODO or in progress (blocked, deferred, proposed, awaiting confirmation)")
	}
	if s.Filtered > 0 {
		parts = append(parts, plural(s.Filtered, "was", "were")+" left out by the filters given")
	}
	if len(parts) == 0 {
		return "Nothing to do: no open tickets."
	}
	return "Nothing is ready: " + strings.Join(parts, "; ") + "."
}

func newNextCmd() *cobra.Command {
	var jsonOut, anyone, begin, fresh bool
	var tags []string
	cmd := &cobra.Command{
		Use:   "next",
		Short: "Show the one ticket to work on now, and why (--begin to claim it)",
		Long: "Picks the single best ticket to work on, and says what decided it.\n\n" +
			"A ticket can be picked when its state is TODO or BEGUN, every ticket it depends on is DONE,\n" +
			"and nobody else holds it. Among those, in this order:\n" +
			"  1. a ticket already in progress, before starting another\n" +
			"  2. an overdue ticket, the most overdue first\n" +
			"  3. priority: 1 first, and a ticket with no priority after all that have one\n" +
			"  4. the nearer due date\n" +
			"  5. the ticket more others are waiting on\n" +
			"  6. the older ticket\n\n" +
			"A due date names a day: a ticket is overdue from the day after.\n\n" +
			"--begin starts something new: it passes over work in progress (as --new does), moves the pick\n" +
			"to BEGUN and assigns it to you, choosing and claiming under the scope's write lock, so agents\n" +
			"that ask at once get different tickets even when they share a name.\n" +
			"--any also considers tickets assigned to someone else; their work in progress is ranked like\n" +
			"any other ticket, never ahead of it, and --begin never takes a ticket that is in progress.\n\n" +
			"--json prints {task, reason, factors, ready, skipped, begun}; task has the fields of `pin ls --json`\n" +
			"and is null when nothing is ready, in which case reason says why. The exit status is 0 either way.",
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
			catalog, err := loadStateCatalog()
			if err != nil {
				failf("Error loading state config: %v\n", err)
				return
			}
			me := currentActor()
			now := time.Now()
			if cmd.Flags().Changed("tag") && len(tags) == 0 {
				failf("--tag needs a tag\n")
				return
			}
			var split []string
			for _, arg := range tags {
				for _, tag := range strings.Split(arg, ",") {
					if tag = strings.TrimSpace(tag); tag == "" {
						failf("--tag needs a tag\n")
						return
					}
					split = append(split, tag)
				}
			}
			tags = split
			// --begin starts something: it never hands back a ticket already
			// in progress. Two agents on one machine share one actor name,
			// so "in progress and yours" would give them both the same one.
			if begin {
				fresh = true
			}

			var reply nextReply
			choose := func() error {
				cands, skipped := pickNext(scopeTickets(root), catalog, me, tags, anyone, fresh, now)
				reply = nextReply{Ready: len(cands), Skipped: skipped, Factors: []string{}}
				if len(cands) == 0 {
					reply.Reason = nothingReason(skipped)
					return nil
				}
				best := cands[0]
				reply.Factors = factorsOf(best, me, now)
				reply.Reason = strings.ToUpper(reply.Factors[0][:1]) + reply.Factors[0][1:]
				if len(reply.Factors) > 1 {
					reply.Reason += "; " + strings.Join(reply.Factors[1:], "; ")
				}
				reply.Reason += "."
				if begin {
					old := best.t.State
					changeState(best.t, task.StateBegun)
					addLog(best.t, fmt.Sprintf("State changed from %s to %s", old, task.StateBegun))
					if was := claimTask(best.t); was != "" {
						fmt.Fprint(os.Stderr, stripControl(fmt.Sprintf("Note: task %d was assigned to %s and is now assigned to %s. A claim is advisory: check with them.\n", best.t.ID, was, best.t.Assignee)))
					}
					if err := best.t.Write(best.t.Path); err != nil {
						return err
					}
					reply.Begun = true
				}
				view := listViews([]*task.Task{best.t})[0]
				reply.Task = &view
				return nil
			}
			if begin {
				// reading the scope happens under the lock, so a burst of
				// callers queues for longer than one lock wait: try again
				for attempt := 0; attempt < 6; attempt++ {
					if err = withProjectWriteLock(root, choose); err == nil || !strings.Contains(err.Error(), "busy") {
						break
					}
				}
			} else {
				err = choose()
			}
			if err != nil {
				failf("Error: %v\n", err)
				return
			}

			if jsonOut {
				if err := writeJSON(reply); err != nil {
					failf("Error encoding JSON: %v\n", err)
				}
				return
			}
			if reply.Task == nil {
				fmt.Println(reply.Reason)
				return
			}
			t := reply.Task
			ref := "#" + strconv.Itoa(t.ID)
			if t.Key != "" {
				ref += " (" + t.Key + ")"
			}
			fmt.Println(stripControl(fmt.Sprintf("Next: %s  %s  [%s]", ref, t.Title, t.State)))
			fmt.Println(stripControl("Why:  " + reply.Reason))
			if reply.Ready > 1 {
				fmt.Printf("      %s could be picked too.\n", plural(reply.Ready-1, "other ticket", "other tickets"))
			}
			if reply.Begun {
				fmt.Printf("Task %d moved to %s and assigned to %s\n", t.ID, task.StateBegun, t.Assignee)
			}
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print JSON: {task, reason, factors, ready, skipped, begun}")
	cmd.Flags().StringArrayVar(&tags, "tag", nil, "pick only among tickets with one of these tags (exact, as `pin ls --tag`)")
	cmd.Flags().BoolVar(&anyone, "any", false, "also consider tickets assigned to someone else")
	cmd.Flags().BoolVar(&fresh, "new", false, "pass over tickets already in progress: pick something to start")
	cmd.Flags().BoolVar(&begin, "begin", false, "start something new: move the pick to BEGUN and assign it to you")
	return cmd
}
