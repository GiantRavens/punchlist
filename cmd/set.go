package cmd

import (
	"fmt"
	"os"
	"strings"
	"time"

	"punchlist/task"

	"github.com/spf13/cobra"
)

// `pin set` (pin #65): several fields of one ticket, changed together.
//
// Each single-field command takes the lock, reads, writes and lets go. A
// caller that wants three changes runs three commands, and when the third
// is refused the first two have landed: the MCP's punchlist_update did
// exactly that. Here every value is checked before anything is written, the
// lock is taken once, and the ticket is written once.
//
// The log still gets one line per field, worded as the single-field commands
// word them: the merge and `pin events` read those lines by their text.

// setPlan is what was asked for; a nil pointer or unset flag changes nothing.
type setPlan struct {
	state       *task.State
	resolution  string // how the ticket ended; goes with a closing state
	pri         *int
	due         *time.Time
	tags        *[]string // replace the whole set
	addTags     []string
	rmTags      []string
	assign      *string // "" clears
	note        string
	privateNote string
}

// applySet makes the changes on t in memory and says what it did. It writes
// nothing. Notes on stderr (a claim taken over, an acceptance by someone who
// does not triage) are returned for the caller to print after the write.
func applySet(t *task.Task, p setPlan, root string, now time.Time) (changes, notices []string) {
	if p.state != nil && t.State != *p.state && stateRoleOrName(t.State) != stateRoleOrName(*p.state) {
		old := t.State
		if was := stateRoleOf(old); (was == "PROPOSED" || was == "NOTDO") && openState(*p.state) && triageHolds(root) {
			notices = append(notices, fmt.Sprintf("Note: task %d was %s and you are not one of this scope's maintainers. Accepting is advisory, like a claim: it is logged under your name, and `pin doctor` lists the ticket until a maintainer accepts it.", t.ID, was))
		}
		changeState(t, *p.state)
		addLog(t, fmt.Sprintf("State changed from %s to %s", old, *p.state))
		changes = append(changes, fmt.Sprintf("state %s -> %s", old, *p.state))
	}
	if p.resolution != "" && t.Resolution != p.resolution {
		t.Resolution = p.resolution
		addLog(t, "Resolved as "+p.resolution)
		changes = append(changes, "resolved as "+p.resolution)
	}
	if p.state != nil && stateRoleOf(*p.state) == "BEGUN" && p.assign == nil {
		before := t.Assignee
		if was := claimTask(t); was != "" {
			notices = append(notices, fmt.Sprintf("Note: task %d was assigned to %s and is now assigned to %s. A claim is advisory: check with them.", t.ID, was, t.Assignee))
		}
		if t.Assignee != before {
			// as `pin begun` does on a ticket already in progress: the
			// claim is the change, and it is written
			changes = append(changes, "assigned to "+t.Assignee)
		}
	}
	if p.assign != nil && t.Assignee != *p.assign {
		was := assignTask(t, *p.assign)
		if *p.assign == "" {
			changes = append(changes, "assignee cleared")
		} else {
			changes = append(changes, "assigned to "+*p.assign)
		}
		if was != "" && *p.assign != "" {
			notices = append(notices, fmt.Sprintf("Note: task %d was assigned to %s and is now assigned to %s. A claim is advisory: check with them.", t.ID, was, *p.assign))
		}
	}
	if p.pri != nil {
		if msg, changed := changePriority(t, *p.pri, now); changed {
			addLog(t, msg)
			changes = append(changes, msg)
		}
	}
	if p.due != nil && (t.Due == nil || !t.Due.Equal(*p.due)) {
		msg := fmt.Sprintf("added due date: %s", p.due.Format(time.RFC3339))
		if t.Due != nil {
			msg = fmt.Sprintf("due date changed to: %s", p.due.Format(time.RFC3339))
		}
		due := *p.due
		t.Due = &due
		addLog(t, msg)
		changes = append(changes, msg)
	}
	before := strings.Join(t.Tags, ",")
	if p.tags != nil {
		t.Tags = dedupeTags(*p.tags)
	}
	if len(p.addTags) > 0 {
		t.Tags = mergeTags(t.Tags, p.addTags)
	}
	if len(p.rmTags) > 0 {
		t.Tags = removeTags(t.Tags, p.rmTags)
	}
	if after := strings.Join(t.Tags, ","); after != before {
		if after == "" {
			changes = append(changes, "tags cleared")
		} else {
			changes = append(changes, "tags "+after)
		}
	}
	if p.note != "" {
		addNote(t, p.note)
		changes = append(changes, "note added")
	}
	if len(changes) > 0 {
		t.UpdatedAt = now
	}
	return changes, notices
}

// stateRoleOrName is what a state means, or its own name where pin knows no
// role for it: FOLLOWUP and CONFIRM are one state under two spellings.
func stateRoleOrName(state task.State) string {
	catalog, err := loadStateCatalog()
	if err != nil {
		return strings.ToUpper(string(state))
	}
	return canonicalizeState(catalog, state)
}

// tagList reads a tag argument in either spelling: a,b or {a,b}.
func tagList(values []string) ([]string, error) {
	var out []string
	for _, v := range values {
		for _, tag := range parseTags(v) {
			tag = strings.TrimSpace(tag)
			if tag == "" {
				continue
			}
			if strings.ContainsAny(tag, " \t\n{}\"'") {
				return nil, fmt.Errorf("tag %q: a tag is one word", tag)
			}
			out = append(out, tag)
		}
	}
	return out, nil
}

func newSetCmd() *cobra.Command {
	var state, resolution, due, assign, note, privateNote string
	var pri int
	var tags, addTags, rmTags []string
	var clearAssign bool
	cmd := &cobra.Command{
		Use:   "set [id]",
		Short: "Change several fields of one ticket together: all of them, or none",
		Long: "Changes several fields of one ticket in one step. Every value is checked before anything is\n" +
			"written; the scope's write lock is taken once and the ticket is written once. If any value is\n" +
			"refused (an unknown state, a priority out of range, a note the credential scan stops), nothing\n" +
			"changes and the error names the field (the credential scan names the line it stopped at).\n\n" +
			"The log gets a line for each field that changed, worded as the single-field commands word it.\n" +
			"A field already at the value asked for is left alone, without a log line.\n\n" +
			"  pin set 12 --state begun --pri 1 --add-tag launch --note \"picked up after the outage\"\n" +
			"  pin set 12 --tags \"\"            clears every tag\n" +
			"  pin set 12 --unassign           clears the assignee\n\n" +
			"--state takes the state's name or alias as the scope's config lists them, and writes the name.\n" +
			"--private-note is kept off the ticket like `pin note --private`. It is checked with the rest\n" +
			"and written first; should the ticket then fail to write, the command says the note stands.",
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			changed := cmd.Flags().Changed
			fail := func(field string, err error) {
				failf("Nothing changed: %s: %v\n", field, err)
			}
			var p setPlan

			// everything that can be checked without the ticket
			if changed("state") {
				target, err := resolveConfiguredState(state)
				if err != nil {
					fail("--state", err)
					return
				}
				p.state = &target
			}
			if changed("as") || (p.state != nil && stateRoleOf(*p.state) == "NOTDO") {
				// the same rule as `pin done` and `pin notdo`: a reason goes with
				// a close, fits its kind, and a not-done close needs one
				role := ""
				if p.state != nil {
					role = stateRoleOf(*p.state)
				}
				switch {
				case changed("as") && role != "DONE" && role != "NOTDO":
					fail("--as", fmt.Errorf("a resolution says how a ticket ended, so it goes with --state done or --state notdo"))
					return
				case changed("as"):
					r, err := task.ParseResolution(resolution)
					if err != nil {
						fail("--as", err)
						return
					}
					if task.ResolutionIsDone(r) != (role == "DONE") {
						fail("--as", fmt.Errorf("%q does not fit --state %s", r, *p.state))
						return
					}
					if own := stateResolutionOf(*p.state); own != "" && own != r {
						fail("--as", fmt.Errorf("%s records %s by itself; leave --as off", *p.state, own))
						return
					}
					p.resolution = r
				case stateResolutionOf(*p.state) == "" && resolutionRequired():
					fail("--state", fmt.Errorf("say why it is not being done with --as REASON, one of %s", strings.Join(task.ResolutionsFor(false), ", ")))
					return
				}
			}
			if changed("pri") {
				if pri < 0 || pri > 10 {
					fail("--pri", fmt.Errorf("priority must be between 0 and 10, got %d", pri))
					return
				}
				p.pri = &pri
			}
			if changed("due") {
				parsed, err := parseDue(due)
				if err != nil {
					fail("--due", err)
					return
				}
				p.due = parsed
			}
			if changed("tags") {
				list, err := tagList(tags)
				if err != nil {
					fail("--tags", err)
					return
				}
				p.tags = &list
			}
			var err error
			if p.addTags, err = tagList(addTags); err != nil {
				fail("--add-tag", err)
				return
			}
			if p.rmTags, err = tagList(rmTags); err != nil {
				fail("--rm-tag", err)
				return
			}
			if changed("add-tag") && len(p.addTags) == 0 {
				fail("--add-tag", fmt.Errorf("names no tag"))
				return
			}
			if changed("rm-tag") && len(p.rmTags) == 0 {
				fail("--rm-tag", fmt.Errorf("names no tag"))
				return
			}
			if changed("assign") && clearAssign {
				fail("--assign", fmt.Errorf("cannot be combined with --unassign"))
				return
			}
			if changed("assign") {
				if strings.TrimSpace(assign) == "" {
					fail("--assign", fmt.Errorf("needs a name; --unassign clears the assignee"))
					return
				}
				who, err := assigneeName(assign)
				if err != nil {
					fail("--assign", err)
					return
				}
				p.assign = &who
			}
			if clearAssign {
				none := ""
				p.assign = &none
			}
			if changed("note") {
				if strings.TrimSpace(note) == "" {
					fail("--note", fmt.Errorf("is empty"))
					return
				}
				// a heading line in a note would open a section of its own:
				// a second ## Log, which `pin doctor --fix` then merges
				if err := checkSectionProse("a note", note); err != nil {
					fail("--note", err)
					return
				}
				p.note = note
			}
			if changed("private-note") {
				if strings.TrimSpace(privateNote) == "" {
					fail("--private-note", fmt.Errorf("is empty"))
					return
				}
				p.privateNote = privateNote
			}
			if p.state == nil && p.pri == nil && p.due == nil && p.tags == nil && len(p.addTags) == 0 && len(p.rmTags) == 0 && p.assign == nil && p.note == "" && p.privateNote == "" {
				failf("Nothing to set: give at least one of --state, --pri, --due, --tags, --add-tag, --rm-tag, --assign, --unassign, --note, --private-note\n")
				return
			}

			id, err := resolveTaskRef(args[0])
			if err != nil {
				failf("Invalid task ID: %v\n", err)
				return
			}
			taskPath, err := findTaskFile(id)
			if err != nil {
				if printNotPunchlistError(err) {
					return
				}
				failf("Error finding task: %v\n", err)
				return
			}
			root, err := punchlistRoot()
			if err != nil {
				failf("Error: %v\n", err)
				return
			}
			t, err := loadTask(taskPath)
			if err != nil {
				failf("Error parsing task: %v\n", err)
				return
			}

			// the private note's preconditions, before the ticket is touched
			notesRoot, notesKey := "", ""
			if p.privateNote != "" {
				if notesRoot, notesKey, err = privateNotesFor(t, true); err != nil {
					fail("--private-note", err)
					return
				}
			}

			changes, notices := applySet(t, p, root, time.Now())
			warning := ""
			if len(changes) > 0 {
				// the credential scan sees the ticket as it would be written,
				// every field at once, and refuses the lot
				if warning, err = secretVerdict(t, taskPath, false); err != nil {
					failf("Nothing changed: the credential scan (--note, --tags, --add-tag or --assign): %v\n", err)
					return
				}
			}
			// The private note goes first. It is the write most likely to
			// fail (a folder that cannot be written), and a note without the
			// ticket change is the lesser half to be left with: it is local,
			// and the command says so.
			if p.privateNote != "" {
				warnSecretsInText("the private note", p.privateNote)
				if err := addPrivateNote(notesRoot, notesKey, p.privateNote); err != nil {
					failf("Nothing changed: --private-note: %v\n", err)
					return
				}
			}
			if len(changes) > 0 {
				if warning != "" {
					fmt.Fprintln(os.Stderr, warning)
				}
				if err := t.Write(taskPath); err != nil {
					if p.privateNote != "" {
						failf("The private note was written, but the ticket was not: %v\n", err)
					} else {
						failf("Nothing changed: %v\n", err)
					}
					return
				}
			}
			if p.privateNote != "" {
				changes = append(changes, "private note added")
			}
			for _, n := range notices {
				fmt.Fprintln(os.Stderr, stripControl(n))
			}
			if len(changes) == 0 {
				fmt.Printf("Task %d unchanged: every field already had the value asked for\n", id)
				return
			}
			fmt.Println(stripControl(fmt.Sprintf("Updated task %d: %s", id, strings.Join(changes, "; "))))
		},
	}
	cmd.Flags().StringVar(&state, "state", "", "move to this state (a name or alias the scope knows)")
	cmd.Flags().StringVar(&resolution, "as", "", "with --state done or notdo: how the ticket ended (already-satisfied, not-to-be-fixed, duplicate, aged-out ...)")
	cmd.Flags().IntVar(&pri, "pri", 0, "set the priority, 1 to 10; 0 clears it")
	cmd.Flags().StringVar(&due, "due", "", "set the due date (a date, or words as 'pin due' reads them: tomorrow, next friday)")
	cmd.Flags().StringArrayVar(&tags, "tags", nil, "replace the tags with exactly these; \"\" clears them")
	cmd.Flags().StringArrayVar(&addTags, "add-tag", nil, "add these tags")
	cmd.Flags().StringArrayVar(&rmTags, "rm-tag", nil, "remove these tags")
	cmd.Flags().StringVar(&assign, "assign", "", "assign to this person")
	cmd.Flags().BoolVar(&clearAssign, "unassign", false, "clear the assignee")
	cmd.Flags().StringVar(&note, "note", "", "add a note")
	cmd.Flags().StringVar(&privateNote, "private-note", "", "add a note kept off the ticket (sharing scopes)")
	return cmd
}
