package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"punchlist/task"

	"github.com/spf13/cobra"
)

// Triage (pin #63). In a shared repo a ticket from an outside contributor
// arrives in the backlog the moment their pull request merges. Nothing marks
// it as not yet looked at, so `pin ls --ready` and `pin next` hand it to the
// next agent as if a maintainer had asked for it.
//
// A scope that triages names its maintainers. A ticket made by anyone else
// is born PROPOSED when it would otherwise be born open, and stays out of
// the ready list until someone moves it on: `pin todo ID` accepts it,
// `pin notdo ID` declines it.
//
// Like a claim, this is advisory. pin cannot know who is typing: an actor is
// a name the machine reports. Anyone can accept a ticket; the log says who
// did, the command says so on stderr, and `pin doctor` lists an open ticket
// that no maintainer has touched.

// maintainerMatch reports whether actor is one of the scope's maintainers. A
// bare name in the list matches that person on any host.
func maintainerMatch(c collabSettings, actor string) bool {
	for _, m := range c.Maintainers {
		if assigneeMatches(actor, m) {
			return true
		}
	}
	return false
}

// triageHolds reports whether a ticket created or shared now, by the current
// actor, should wait as PROPOSED.
func triageHolds(root string) bool {
	c, err := loadCollab(root)
	if err != nil || !c.Triage {
		return false
	}
	return !maintainerMatch(c, currentActor())
}

// openState reports a state a ticket is worked from: TODO or BEGUN.
func openState(state task.State) bool {
	catalog, err := loadStateCatalog()
	if err != nil {
		return state == task.StateTodo || state == task.StateBegun
	}
	role := stateRole(catalog, state)
	return role == "TODO" || role == "BEGUN"
}

const proposedNote = "this scope triages new tickets, and you are not one of its maintainers. A maintainer accepts it with `pin todo ID` or declines it with `pin notdo ID`."

// creatorOf is the actor on a ticket's "Created task" line, or "".
func creatorOf(t *task.Task) string {
	for _, e := range logEntriesOf(t) {
		first, _, _ := strings.Cut(entryStamp.ReplaceAllString(e.text, ""), "\n")
		actor, rest := logLineActor(first)
		if strings.EqualFold(rest, "Created task") {
			return actor
		}
	}
	return ""
}

// touchedByMaintainer reports whether any log line of the ticket was written
// by a maintainer: a state change, an assignment, a priority. Any of them
// shows the ticket was seen.
func touchedByMaintainer(c collabSettings, t *task.Task) bool {
	for _, e := range logEntriesOf(t) {
		first, _, _ := strings.Cut(e.text, "\n")
		if actor, _ := logLineActor(first); actor != "" && maintainerMatch(c, actor) {
			return true
		}
	}
	return false
}

// triageBypassed is the doctor check: an open, shared ticket made since
// triage began that no maintainer has touched.
func triageBypassed(root string, c collabSettings, t *task.Task) bool {
	if !c.Triage || c.TriageSince == nil || t.CreatedAt.Before(*c.TriageSince) {
		return false
	}
	if !openState(t.State) {
		return false
	}
	if c.Sharing && isPrivatePath(root, t.Path) {
		return false
	}
	return !touchedByMaintainer(c, t)
}

// triageRow is one PROPOSED ticket in the queue.
type triageRow struct {
	ID         int       `json:"id"`
	Key        string    `json:"key,omitempty"`
	Title      string    `json:"title"`
	ProposedBy string    `json:"proposed_by,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	From       string    `json:"from,omitempty"`
	Path       string    `json:"path"`
}

type triageReply struct {
	Triage      bool        `json:"triage"`
	Since       *time.Time  `json:"since,omitempty"`
	Maintainers []string    `json:"maintainers"`
	YouAreOne   bool        `json:"you_are_a_maintainer"`
	Proposed    []triageRow `json:"proposed"`
}

func cleanMaintainer(name string) (string, error) {
	name = sanitizeActor(strings.TrimPrefix(strings.TrimSpace(name), "@"))
	if name == "" {
		return "", fmt.Errorf("a maintainer needs a name")
	}
	if _, err := strconv.Atoi(name); err == nil {
		return "", fmt.Errorf("%q is a number, not a name", name)
	}
	return name, nil
}

func newTriageCmd() *cobra.Command {
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "triage",
		Short: "Show the tickets waiting to be accepted, and who may accept them",
		Long: "In a scope that triages, a ticket made by someone who is not a maintainer is born PROPOSED:\n" +
			"it is not in `pin ls --ready` and `pin next` never picks it, until a maintainer accepts it\n" +
			"(`pin todo ID`) or declines it (`pin notdo ID`). `pin triage` lists what is waiting.\n\n" +
			"  pin triage on [NAME...]   start triaging; NAME... are the maintainers (default: you)\n" +
			"  pin triage add NAME...    add maintainers\n" +
			"  pin triage rm NAME...     remove maintainers\n" +
			"  pin triage off            stop; tickets already PROPOSED stay so until moved\n\n" +
			"A maintainer is an actor name as on a log line: a bare name matches that person on any host,\n" +
			"name@host matches exactly. Triage is advisory, like a claim: pin cannot know who is typing.\n" +
			"Anyone can move a PROPOSED ticket on; the log records who did, and `pin doctor` lists an open\n" +
			"ticket no maintainer has touched (triage_bypassed).\n\n" +
			"Anyone can also propose by hand, in any scope: `pin propose \"title\"` or `pin propose ID`.",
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
			c, err := loadCollab(root)
			if err != nil {
				failf("Error: %v\n", err)
				return
			}
			catalog, err := loadStateCatalog()
			if err != nil {
				failf("Error loading state config: %v\n", err)
				return
			}
			reply := triageReply{Triage: c.Triage, Since: c.TriageSince, Maintainers: append([]string{}, c.Maintainers...),
				YouAreOne: maintainerMatch(c, currentActor()), Proposed: []triageRow{}}
			for _, t := range scopeTickets(root) {
				if stateRole(catalog, t.State) != "PROPOSED" {
					continue
				}
				reply.Proposed = append(reply.Proposed, triageRow{ID: t.ID, Key: t.Key, Title: t.Title,
					ProposedBy: creatorOf(t), CreatedAt: t.CreatedAt, From: t.From, Path: t.Path})
			}
			sort.SliceStable(reply.Proposed, func(i, j int) bool {
				return reply.Proposed[i].CreatedAt.Before(reply.Proposed[j].CreatedAt)
			})
			if jsonOut {
				out, err := json.MarshalIndent(reply, "", "  ")
				if err != nil {
					failf("Error encoding JSON: %v\n", err)
					return
				}
				fmt.Println(string(out))
				return
			}
			if c.Triage {
				who := "nobody (add one with `pin triage add NAME`)"
				if len(c.Maintainers) > 0 {
					who = strings.Join(c.Maintainers, ", ")
				}
				fmt.Printf("Triage is on. Maintainers: %s\n", stripControl(who))
				if !reply.YouAreOne {
					fmt.Printf("You (%s) are not one: tickets you create that would travel are born PROPOSED.\n", currentActor())
				}
			} else {
				fmt.Println("Triage is off: new tickets are born in the state asked for. `pin triage on` starts it.")
			}
			if len(reply.Proposed) == 0 {
				fmt.Println("Nothing is waiting to be accepted.")
				return
			}
			fmt.Printf("%s waiting (accept with `pin todo ID`, decline with `pin notdo ID`):\n", plural(len(reply.Proposed), "ticket", "tickets"))
			for _, r := range reply.Proposed {
				by := ""
				if r.ProposedBy != "" {
					by = "  [" + r.ProposedBy + "]"
				}
				fmt.Println(stripControl(fmt.Sprintf("  #%d  %s  %s%s", r.ID, r.CreatedAt.Local().Format("2006-01-02"), r.Title, by)))
			}
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print JSON: {triage, since, maintainers, you_are_a_maintainer, proposed}")

	change := func(use, short string, apply func(c *collabSettings, names []string) (string, error)) *cobra.Command {
		return &cobra.Command{
			Use:   use,
			Short: short,
			Run: func(cmd *cobra.Command, args []string) {
				root, err := punchlistRoot()
				if err != nil {
					if printNotPunchlistError(err) {
						return
					}
					failf("Error: %v\n", err)
					return
				}
				var names []string
				for _, a := range args {
					n, err := cleanMaintainer(a)
					if err != nil {
						failf("Error: %v\n", err)
						return
					}
					names = append(names, n)
				}
				err = withProjectWriteLock(root, func() error {
					c, err := loadCollab(root)
					if err != nil {
						return err
					}
					msg, err := apply(&c, names)
					if err != nil {
						return err
					}
					if c.Triage && (c.MinPin == "" || versionLess(c.MinPin, collabMinPin)) {
						c.MinPin = collabMinPin // an older pin knows neither the setting nor the state
					}
					if err := saveCollab(root, c); err != nil {
						return err
					}
					fmt.Println(msg)
					return nil
				})
				if err != nil {
					failf("Error: %v\n", err)
				}
			},
		}
	}
	add := func(c *collabSettings, names []string) {
		for _, n := range names {
			known := false
			for _, m := range c.Maintainers {
				if strings.EqualFold(m, n) {
					known = true
				}
			}
			if !known {
				c.Maintainers = append(c.Maintainers, n)
			}
		}
		sort.Strings(c.Maintainers)
	}
	cmd.AddCommand(change("on [NAME...]", "Start triaging; NAME... are the maintainers (default: you)", func(c *collabSettings, names []string) (string, error) {
		if len(names) == 0 && len(c.Maintainers) == 0 {
			me := actorName(currentActor())
			if me == "" {
				return "", fmt.Errorf("name a maintainer: your own name is empty (PIN_ACTOR=%q)", os.Getenv("PIN_ACTOR"))
			}
			names = []string{me}
		}
		add(c, names)
		if !c.Triage {
			now := time.Now().UTC().Truncate(time.Second)
			c.Triage, c.TriageSince = true, &now
		}
		return "Triage is on. Maintainers: " + strings.Join(c.Maintainers, ", ") + "\nA ticket made by anyone else is born PROPOSED and stays out of `pin ls --ready` and `pin next` until accepted.", nil
	}))
	cmd.AddCommand(change("off", "Stop triaging; tickets already PROPOSED stay so until moved", func(c *collabSettings, names []string) (string, error) {
		if len(names) > 0 {
			return "", fmt.Errorf("`pin triage off` takes no names")
		}
		c.Triage, c.TriageSince = false, nil
		return "Triage is off. The maintainer list is kept. Tickets already PROPOSED stay so until someone moves them.", nil
	}))
	cmd.AddCommand(change("add NAME...", "Add maintainers", func(c *collabSettings, names []string) (string, error) {
		if len(names) == 0 {
			return "", fmt.Errorf("name at least one maintainer")
		}
		add(c, names)
		return "Maintainers: " + strings.Join(c.Maintainers, ", "), nil
	}))
	cmd.AddCommand(change("rm NAME...", "Remove maintainers", func(c *collabSettings, names []string) (string, error) {
		if len(names) == 0 {
			return "", fmt.Errorf("name at least one maintainer")
		}
		var kept []string
		for _, m := range c.Maintainers {
			drop := false
			for _, n := range names {
				if strings.EqualFold(m, n) {
					drop = true
				}
			}
			if !drop {
				kept = append(kept, m)
			}
		}
		if len(kept) == len(c.Maintainers) {
			return "", fmt.Errorf("none of %s is a maintainer (they are: %s)", strings.Join(names, ", "), strings.Join(c.Maintainers, ", "))
		}
		c.Maintainers = kept
		if len(kept) == 0 {
			if c.Triage {
				return "No maintainers are left, and triage is on: every new ticket will be born PROPOSED and nobody is named to accept it. Add one with `pin triage add NAME`.", nil
			}
			return "No maintainers are left.", nil
		}
		return "Maintainers: " + strings.Join(kept, ", "), nil
	}))
	return cmd
}

// --- from: where a ticket came from ---

// resolveFromRef turns what was typed after from: into what is stored: the
// key of the ticket named, or its shared number where it has no key.
func resolveFromRef(value string) (string, error) {
	value = strings.TrimPrefix(strings.TrimSpace(value), "#")
	if value == "" {
		return "", fmt.Errorf("from: needs a ticket (a number or a key)")
	}
	id, err := resolveTaskRef(value)
	if err != nil {
		return "", fmt.Errorf("from:%s: %w", value, err)
	}
	path, err := findTaskFile(id)
	if err != nil {
		return "", fmt.Errorf("from:%s: %w", value, err)
	}
	key, shared, _, _ := readIdentity(path)
	if key != "" {
		return strings.ToLower(key), nil
	}
	if shared == 0 {
		shared = id
	}
	return strconv.Itoa(shared), nil
}

// fromTask finds the ticket a from: value names in this checkout, or nil: it
// may be private to another clone, or deleted.
func fromTask(tickets []*task.Task, from string) *task.Task {
	from = strings.ToLower(strings.TrimSpace(from))
	if from == "" {
		return nil
	}
	n, numeric := 0, false
	if v, err := strconv.Atoi(from); err == nil {
		n, numeric = v, true
	}
	for _, t := range tickets {
		switch {
		case !numeric && strings.EqualFold(t.Key, from):
			return t
		case numeric && !t.LocalNumber && t.ID == n:
			return t
		case numeric && t.LocalNumber && t.LegacyID == n:
			return t // written before the scope moved to keys
		}
	}
	return nil
}

// spawnedBy lists the tickets whose from: names t, oldest first.
func spawnedBy(tickets []*task.Task, t *task.Task) []*task.Task {
	var out []*task.Task
	for _, other := range tickets {
		if other.From == "" || other == t || other.Path == t.Path {
			continue
		}
		if src := fromTask(tickets, other.From); src != nil && src.Path == t.Path {
			out = append(out, other)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// describeFrom is the line `pin show` and `pin deps` print for a from: value.
func describeFrom(tickets []*task.Task, from string) string {
	if src := fromTask(tickets, from); src != nil {
		return fmt.Sprintf("#%d %s - %s", src.ID, src.State, src.Title)
	}
	return from + " (not in this checkout: private elsewhere, or removed)"
}
