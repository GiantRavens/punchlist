package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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

const proposedNote = "this scope triages new tickets, and you are not one of its maintainers. A maintainer accepts it with `pin triage accept ID` (or `pin todo ID`), or declines it with `pin notdo ID`."

// stateRoleOf is stateRole with the scope's own catalog.
func stateRoleOf(state task.State) string {
	catalog, err := loadStateCatalog()
	if err != nil {
		return strings.ToUpper(string(state))
	}
	return stateRole(catalog, state)
}

// proposedState is PROPOSED as this scope spells it.
func proposedState() task.State {
	if catalog, err := loadStateCatalog(); err == nil {
		if name, ok := catalog.Resolve(string(task.StateProposed)); ok {
			return task.State(name)
		}
	}
	return task.StateProposed
}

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

// triageAcceptedNote is the log line `pin triage accept` writes.
const triageAcceptedNote = "Triage: accepted"

// acceptedByLog reads a ticket's log, in order, for the one thing triage is
// about: did a maintainer put this ticket into the backlog?
//
// A ticket is accepted when a maintainer created it, moved it into an open
// state, or said so with `pin triage accept`. Once accepted it stays so while
// people work it: starting it, blocking and unblocking it, finishing and
// reopening it are anyone's to do. It stops being accepted when it is
// proposed again or declined (NOTDO), and then only a maintainer brings it
// back.
//
// What does not count: a maintainer's priority, assignment or note on a
// ticket still waiting. Looking at a proposal is not accepting it.
func acceptedByLog(c collabSettings, t *task.Task) bool {
	catalog, err := loadStateCatalog()
	if err != nil {
		return false
	}
	accepted := false
	for _, e := range logEntriesOf(t) {
		first, _, _ := strings.Cut(entryStamp.ReplaceAllString(e.text, ""), "\n")
		actor, rest := logLineActor(first)
		maintainer := actor != "" && maintainerMatch(c, actor)
		switch {
		case strings.EqualFold(rest, "Created task"):
			accepted = maintainer
		case rest == triageAcceptedNote:
			if maintainer {
				accepted = true
			}
		case stateChangeRe.MatchString(rest):
			m := stateChangeRe.FindStringSubmatch(rest)
			from, to := stateRole(catalog, task.State(m[1])), stateRole(catalog, task.State(m[2]))
			switch {
			case to == "PROPOSED" || to == "NOTDO":
				accepted = false
			case to == "TODO" || to == "BEGUN":
				if maintainer {
					accepted = true
				} else if from == "PROPOSED" || from == "NOTDO" {
					accepted = false
				}
			}
		}
	}
	return accepted
}

// triageBaseline tells which tickets were already in the scope when triage
// was switched on: those are not judged. By the clock that would be "created
// before triage_since", but a ticket written on a branch last week and merged
// today was created before and arrived after, and it is exactly the ticket
// triage is for. So where the scope is in git, the baseline is the tickets in
// the commit that turned triage on (HEAD, while that is not yet committed).
// Outside git the clock is all there is.
func triageBaseline(root string, c collabSettings) func(*task.Task) bool {
	byClock := func(t *task.Task) bool {
		return c.TriageSince != nil && t.CreatedAt.Before(*c.TriageSince)
	}
	top, err := gitTopLevel(root)
	if err != nil {
		return byClock
	}
	relCollab, err1 := filepath.Rel(top, collabPath(root))
	relTasks, err2 := filepath.Rel(top, filepath.Join(root, "tasks"))
	if err1 != nil || err2 != nil {
		return byClock
	}
	commit, _ := git(top, "log", "-1", "--format=%H", "-Striage: true", "--", filepath.ToSlash(relCollab))
	if commit == "" {
		commit = "HEAD"
	}
	listing, err := git(top, "ls-tree", "-r", "-z", "--name-only", "--full-tree", commit, "--", filepath.ToSlash(relTasks))
	if err != nil {
		return byClock // no commit yet
	}
	// a ticket is known by what leads its file name, its number or its key,
	// which a retitle does not change
	lead := func(path string) string {
		name, _, _ := strings.Cut(filepath.Base(path), "-")
		return strings.ToLower(name)
	}
	there := map[string]bool{}
	for _, p := range strings.Split(listing, "\x00") {
		if strings.HasSuffix(p, ".md") {
			there[lead(p)] = true
		}
	}
	return func(t *task.Task) bool { return there[lead(t.Path)] }
}

// triageBypassed is the doctor check: an open ticket that travels, was not
// in the scope when triage began, and that no maintainer has accepted.
func triageBypassed(root string, c collabSettings, t *task.Task, baseline func(*task.Task) bool) bool {
	if !c.Triage || !openState(t.State) {
		return false
	}
	if c.Sharing && isPrivatePath(root, t.Path) {
		return false
	}
	if baseline != nil && baseline(t) {
		return false
	}
	return !acceptedByLog(c, t)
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
			"  pin triage accept ID...   accept: a PROPOSED ticket moves to TODO; an open one is marked accepted\n" +
			"  pin triage add NAME...    add maintainers\n" +
			"  pin triage rm NAME...     remove maintainers\n" +
			"  pin triage off            stop; tickets already PROPOSED stay so until moved\n\n" +
			"A maintainer is an actor name as on a log line: a bare name matches that person on any host,\n" +
			"name@host matches exactly. Triage is advisory, like a claim: pin cannot know who is typing.\n" +
			"Anyone can move a PROPOSED ticket on; the log records who did, and `pin doctor` lists an open\n" +
			"ticket that no maintainer has accepted (triage_bypassed). Accepted means: a maintainer created\n" +
			"it, moved it into TODO or BEGUN, or ran `pin triage accept`. A maintainer's priority, note or\n" +
			"assignment on a waiting ticket does not accept it. Tickets already in the scope when triage was\n" +
			"switched on are not judged. An agent (agent:NAME) is not the person NAME.\n\n" +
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
		if catalog, err := loadStateCatalog(); err == nil {
			if role := stateRole(catalog, task.StateProposed); role != "PROPOSED" {
				return "", fmt.Errorf("this scope's config uses the name PROPOSED for its %s state, so there is no state for a held ticket to wait in. Give PROPOSED a state of its own in .punchlist/config.yaml first", role)
			}
		}
		if len(names) == 0 && len(c.Maintainers) == 0 {
			me := actorName(currentActor())
			if me == "" {
				return "", fmt.Errorf("name a maintainer: your own name is empty (PIN_ACTOR=%q)", os.Getenv("PIN_ACTOR"))
			}
			if strings.HasPrefix(me, "agent:") {
				// every agent session on every machine shares this name: as
				// the maintainer it would exempt all of them
				return "", fmt.Errorf("name the maintainers: you are running as %s, a name every agent shares, so it cannot be the default. For example: pin triage on alice", me)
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
	cmd.AddCommand(&cobra.Command{
		Use:   "accept ID...",
		Short: "Accept tickets into the backlog: a PROPOSED one moves to TODO, an open one is marked accepted",
		Args:  cobra.MinimumNArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			root, err := punchlistRoot()
			if err != nil {
				if printNotPunchlistError(err) {
					return
				}
				failf("Error: %v\n", err)
				return
			}
			ids, err := parseTaskIDs(args)
			if err != nil {
				failf("Invalid task IDs: %v\n", err)
				return
			}
			err = withProjectWriteLock(root, func() error {
				c, err := loadCollab(root)
				if err != nil {
					return err
				}
				if !maintainerMatch(c, currentActor()) {
					fmt.Fprintf(os.Stderr, "Note: you (%s) are not one of this scope's maintainers (%s). The acceptance is logged under your name and does not count: `pin doctor` keeps listing the ticket.\n", currentActor(), strings.Join(c.Maintainers, ", "))
				}
				for _, id := range ids {
					path, err := findTaskFile(id)
					if err != nil {
						return err
					}
					t, err := loadTask(path)
					if err != nil {
						return err
					}
					switch {
					case t.State == task.StateProposed || stateRoleOf(t.State) == "PROPOSED":
						old := t.State
						changeState(t, task.StateTodo)
						addLog(t, fmt.Sprintf("State changed from %s to %s", old, task.StateTodo))
					case !openState(t.State):
						return fmt.Errorf("task %d is %s: accept is for a proposed ticket or an open one. Move it with `pin todo %d`", id, t.State, id)
					}
					addLog(t, triageAcceptedNote)
					if err := t.Write(path); err != nil {
						return err
					}
					fmt.Printf("Task %d accepted (%s)\n", id, t.State)
				}
				return nil
			})
			if err != nil {
				failf("Error: %v\n", err)
			}
		},
	})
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
