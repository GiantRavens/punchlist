package cmd

import (
	"fmt"
	"os"
	"strings"

	"punchlist/task"

	"github.com/spf13/cobra"
)

// Radar sent a fixed problem back to the person who filed it, in a state
// called Verify, and only they closed it. pin takes the same step for a scope
// that wants it (design/radar-isms.md): the one who did the work says
// `pin fixed`, and someone else says `pin verified` or `pin reopen`.
//
// A scope has the step when its config lists a VERIFY state. Like a claim it
// is advisory, because pin cannot know who is typing: `pin done` still closes
// a ticket, and the log then says it was closed unverified.

const noVerifyMessage = `This scope has no VERIFY state, so a ticket is closed by whoever finishes it: pin done ID

To have work checked by someone other than the one who did it, add the state under
"states:" in .punchlist/config.yaml:

    - name: VERIFY
      aliases: [verify]
      tui_hotkey: v

Then: pin fixed ID (the work is done, please check), pin verified ID (checked, close it),
pin reopen ID "what is still wrong" (send it back).
`

// verifyState is the scope's VERIFY state, if its config lists one.
func verifyState() (task.State, bool) {
	catalog, err := loadStateCatalog()
	if err != nil {
		return "", false
	}
	if canonical, known := catalog.Resolve("VERIFY"); known {
		return task.State(canonical), true
	}
	return "", false
}

// sameActor compares two actors by name, so one person's machines count as
// one person.
func sameActor(a, b string) bool {
	return a != "" && b != "" && strings.EqualFold(actorName(a), actorName(b))
}

// eachTask runs change on every named ticket and writes those it changed.
func eachTask(refs []string, change func(t *task.Task) (said string, err error)) {
	for _, ref := range refs {
		t, path, err := loadByRef(ref)
		if err != nil {
			failf("Task %q: %v\n", ref, err)
			continue
		}
		said, err := change(t)
		if err != nil {
			failf("Task %d: %v\n", t.ID, err)
			continue
		}
		if err := t.Write(path); err != nil {
			failf("Error updating task %d: %v\n", t.ID, err)
			continue
		}
		fmt.Println(stripControl(fmt.Sprintf("Task %d %s", t.ID, said)))
	}
}

func newFixedCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "fixed [id ...]",
		Short: "Say the work is done and ask someone else to check it (moves to VERIFY)",
		Long: "Say the work on a ticket is done, and hand it to someone else to check.\n\n" +
			"The ticket moves to VERIFY and is assigned to you if nobody held it, so the record shows\n" +
			"who did the work. Its originator, or anyone but you, then runs `pin verified` to close it\n" +
			"or `pin reopen` to send it back. `pin ls --to-verify` lists what is waiting for you to check.\n\n" +
			"Only in a scope whose config lists a VERIFY state; elsewhere this says how to add it.",
		Args: cobra.MinimumNArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			target, ok := verifyState()
			if !ok {
				failf("%s", noVerifyMessage)
				return
			}
			eachTask(args, func(t *task.Task) (string, error) {
				switch stateRoleOf(t.State) {
				case "VERIFY":
					return "", fmt.Errorf("is already waiting to be verified")
				case "DONE", "NOTDO":
					return "", fmt.Errorf("is closed (%s); `pin reopen %d` first", t.State, t.ID)
				}
				old := t.State
				changeState(t, target)
				addLog(t, fmt.Sprintf("State changed from %s to %s", old, target))
				if t.Assignee == "" {
					claimTask(t) // whoever says it is fixed did the work
				}
				who := "someone else"
				if t.Originator != "" && !sameActor(t.Originator, t.Assignee) {
					who = t.Originator
				}
				return fmt.Sprintf("moved to %s: waiting for %s to check it", target, who), nil
			})
		},
	}
}

func newVerifiedCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "verified [id ...]",
		Short: "Close a ticket you checked: the work someone else did is right (VERIFY to DONE)",
		Long: "Close tickets that are waiting in VERIFY, after checking the work.\n\n" +
			"The one who did the work (the assignee) cannot verify it. That is the point of the step.\n" +
			"If you did the work and nobody else will check it, `pin done ID` closes it, and the log\n" +
			"says it was closed without being verified.\n\n" +
			"An agent that checks another agent's work needs its own name: set PIN_ACTOR, for example\n" +
			"PIN_ACTOR=agent:skeptic, or every agent session counts as the same actor.",
		Args: cobra.MinimumNArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			if _, ok := verifyState(); !ok {
				failf("%s", noVerifyMessage)
				return
			}
			me := currentActor()
			eachTask(args, func(t *task.Task) (string, error) {
				if stateRoleOf(t.State) != "VERIFY" {
					return "", fmt.Errorf("is %s, not waiting to be verified", t.State)
				}
				if sameActor(t.Assignee, me) {
					return "", fmt.Errorf("was done by you (%s), so someone else verifies it. To close it yourself: pin done %d", t.Assignee, t.ID)
				}
				old := t.State
				changeState(t, task.StateDone)
				addLog(t, fmt.Sprintf("State changed from %s to %s", old, task.StateDone))
				addLog(t, "Verified")
				return "verified and closed", nil
			})
		},
	}
}

func newReopenCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "reopen [id ...] [\"what is still wrong\"]",
		Short: "Send a ticket back to TODO from VERIFY or from closed, with the reason",
		Long: "Send tickets back to TODO: a fix that did not hold, or a closure that was wrong.\n\n" +
			"  pin reopen 12 \"still fails on an empty file\"\n\n" +
			"The last argument, when it is not a ticket, is recorded as the reason; a bare number is\n" +
			"always read as a ticket. The assignee is\n" +
			"kept, so the ticket goes back to whoever did the work. How it ended is cleared.",
		Args: cobra.MinimumNArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			reason := ""
			// a bare number is always a ticket, so `pin reopen 12 34` reopens two
			// whether or not 34 exists; a reason has words in it
			if n := len(args); n > 1 && !isAllDigits(strings.TrimSpace(args[n-1])) {
				if _, err := resolveTaskRef(args[n-1]); err != nil {
					reason, args = strings.TrimSpace(args[n-1]), args[:n-1]
				}
			}
			eachTask(args, func(t *task.Task) (string, error) {
				role := stateRoleOf(t.State)
				if role != "VERIFY" && role != "DONE" && role != "NOTDO" {
					return "", fmt.Errorf("is %s, which is already open", t.State)
				}
				old := t.State
				changeState(t, task.StateTodo)
				addLog(t, fmt.Sprintf("State changed from %s to %s", old, task.StateTodo))
				line := "Reopened"
				if role == "VERIFY" {
					line = "Sent back from " + string(old)
				}
				if reason != "" {
					line += ": " + reason
				}
				addLog(t, line)
				to := ""
				if t.Assignee != "" {
					to = ", back with " + t.Assignee
				}
				return "reopened" + to, nil
			})
		},
	}
}

// noteUnverifiedClose adds a log line when a ticket waiting in VERIFY is
// closed by the one who did the work. It is allowed, and it is said.
func noteUnverifiedClose(t *task.Task, oldState, newState task.State) {
	if stateRoleOf(oldState) != "VERIFY" || stateRoleOf(newState) != "DONE" {
		return
	}
	if sameActor(t.Assignee, currentActor()) {
		addLog(t, "Closed without being verified: the one who did the work closed it")
		fmt.Fprintf(os.Stderr, "Note: task %d was waiting to be verified and you did the work. It is closed, and the log says it was not verified.\n", t.ID)
	}
}

// toVerify reports a ticket waiting for this actor to check: in VERIFY, not
// their own work, and filed by them or by nobody on record.
func toVerify(t *task.Task, me string) bool {
	if stateRoleOf(t.State) != "VERIFY" || sameActor(t.Assignee, me) {
		return false
	}
	return t.Originator == "" || sameActor(t.Originator, me)
}
