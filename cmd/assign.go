package cmd

import (
	"fmt"
	"strconv"
	"strings"

	"punchlist/task"

	"github.com/spf13/cobra"
)

// Assignee (pin #61). Nothing on a ticket used to say who was working it, so
// two people, or two agent worktrees, could do the same work and learn of it
// at merge. `assignee:` is who has claimed a ticket: an actor, as on a log
// line. `pin begun` writes it; `pin assign` sets or clears it by hand.
//
// A claim is advisory. pin never refuses one and never locks a ticket: it
// records the claim, says so when it replaces someone else's, and lets the
// merge and `pin doctor` show two claims made apart. The habit that makes a
// claim worth something is to land it early: push it, or open a draft pull
// request.

// claimTask assigns the task to whoever is running pin, and logs it. It
// returns the previous assignee when that was someone else, "" otherwise.
func claimTask(t *task.Task) (was string) {
	return assignTask(t, currentActor())
}

// assignTask sets (or with who == "" clears) the assignee and logs the
// change. It returns the previous assignee when it was a different person.
func assignTask(t *task.Task, who string) (was string) {
	if t.Assignee == who {
		return ""
	}
	prev := t.Assignee
	t.Assignee = who
	switch {
	case who == "":
		addLog(t, fmt.Sprintf("Assignee cleared (was %s)", prev))
	case prev == "":
		addLog(t, "Assigned to "+who)
	default:
		addLog(t, fmt.Sprintf("Assigned to %s (was %s)", who, prev))
	}
	return prev
}

// actorName is the person in an actor: skip@futhark and skip@mjolnir are
// both skip.
func actorName(actor string) string {
	name, _, _ := strings.Cut(actor, "@")
	return name
}

// assigneeName checks what was typed as a person to assign to, for `pin
// assign` and `pin set --assign` alike.
func assigneeName(arg string) (string, error) {
	who := sanitizeActor(arg)
	if who == "" || strings.HasPrefix(who, "@") {
		return "", fmt.Errorf("%q is not a name pin can record", arg)
	}
	// `pin assign 4 5` is someone who forgot the name, not a person called 5
	named := isExactKey(strings.ToLower(who))
	if n, numErr := strconv.Atoi(who); numErr == nil {
		_, findErr := findTaskFile(n)
		named = findErr == nil // a number with no ticket behind it may be a staff id
	}
	if named {
		return "", fmt.Errorf("%q names a ticket, not a person", who)
	}
	return who, nil
}

// assigneeMatches reports whether an assignee is the person asked for. A
// full actor (name@host) must match exactly; a bare name matches that person
// on any host.
func assigneeMatches(assignee, want string) bool {
	if assignee == "" || want == "" {
		return false
	}
	if strings.Contains(want, "@") {
		return strings.EqualFold(assignee, want)
	}
	return strings.EqualFold(actorName(assignee), want)
}

func newAssignCmd() *cobra.Command {
	var clear, me bool
	cmd := &cobra.Command{
		Use:   "assign ID... WHO",
		Short: "Say who is on a ticket (pin begun does this for you)",
		Long: "Sets the assignee of one or more tickets: `pin assign 12 15 alice`. `--me` assigns them to you;\n" +
			"`--clear` removes the assignee. `pin begun` assigns a ticket to whoever runs it.\n\n" +
			"An assignee is a claim, and a claim is advisory: pin records it and never refuses one. Assigning a\n" +
			"ticket that someone else holds takes it over and says so. If two people claim one ticket on\n" +
			"different branches, the merge keeps the later claim, writes the other into the log, and\n" +
			"`pin doctor` lists the ticket until `pin resolve --confirm ID`.\n\n" +
			"Land a claim early, so others see it: push it to the default branch, or open a draft pull request.\n" +
			"`pin ls --mine`, `pin ls --assignee alice` and `pin ls --unassigned` filter by it.",
		Args: cobra.MinimumNArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			who := ""
			idArgs := args
			switch {
			case clear && me:
				failf("--clear and --me cannot both be given\n")
				return
			case me:
				who = currentActor()
			case !clear:
				if len(args) < 2 {
					failf("Say who: pin assign ID... WHO (or --me, or --clear)\n")
					return
				}
				idArgs = args[:len(args)-1]
				var nameErr error
				if who, nameErr = assigneeName(args[len(args)-1]); nameErr != nil {
					failf("%v. Say who: pin assign ID... WHO (or --me, or --clear)\n", nameErr)
					return
				}
			}
			ids, err := parseTaskIDs(idArgs)
			if err != nil {
				failf("Invalid task IDs: %v\n", err)
				return
			}
			// every ticket is found before any is changed
			paths := make([]string, len(ids))
			for i, id := range ids {
				if paths[i], err = findTaskFile(id); err != nil {
					if printNotPunchlistError(err) {
						return
					}
					failf("Nothing was changed: %v\n", err)
					return
				}
			}
			for i, id := range ids {
				t, err := loadTask(paths[i])
				if err != nil {
					failf("Error parsing task %d: %v\n", id, err)
					continue
				}
				if t.Assignee == who {
					if who == "" {
						fmt.Printf("Task %d has no assignee.\n", id)
					} else {
						fmt.Printf("Task %d is already assigned to %s.\n", id, who)
					}
					continue
				}
				was := assignTask(t, who)
				if err := writeTaskChecked(t, paths[i]); err != nil {
					failf("Error writing task %d: %v\n", id, err)
					continue
				}
				switch {
				case who == "":
					fmt.Printf("Task %d: assignee cleared (was %s)\n", id, was)
				case was != "":
					fmt.Printf("Task %d assigned to %s (was %s)\n", id, who, was)
				default:
					fmt.Printf("Task %d assigned to %s\n", id, who)
				}
			}
		},
	}
	cmd.Flags().BoolVar(&clear, "clear", false, "remove the assignee")
	cmd.Flags().BoolVar(&me, "me", false, "assign to yourself")
	return cmd
}
