package cmd

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// a note list item: "- <timestamp>: <message>" under ## Notes. The capture is
// everything after the leading "- " so the index/display matches the file.
var noteItemRe = regexp.MustCompile(`^- (.+)$`)

// create the note command (add on the bare form; ls/rm as subcommands)
func newNoteCmd() *cobra.Command {
	var private bool
	cmd := &cobra.Command{
		Use:   "note [id] [message]",
		Short: "Add a note to a task (or `note ls`/`note rm`)",
		Long: "Adds a note to a ticket's ## Notes.\n\n" +
			"`--private` keeps the note off the ticket: it is written to tasks/private/notes/, which git\n" +
			"ignores, and is attached to the ticket by its key. Use it for the detail that must not travel\n" +
			"with a shared ticket (an internal host, a bucket, a customer's name). `pin show` prints private\n" +
			"notes in a section of their own; `pin note ls --private` and `pin note rm --private` manage them.\n" +
			"A private note is still no place for a credential: name where it lives.",
		Args: cobra.ExactArgs(2),
		Run: func(cmd *cobra.Command, args []string) {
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

			t, err := loadTask(taskPath)
			if err != nil {
				failf("Error parsing task: %v\n", err)
				return
			}

			if !private {
				if err := checkSectionProse("a note", args[1]); err != nil {
					failf("%v\n", err)
					return
				}
			}
			if private {
				root, key, err := privateNotesFor(t, true)
				if err != nil {
					failf("Error: %v\n", err)
					return
				}
				warnSecretsInText("the private note", args[1])
				if err := addPrivateNote(root, key, args[1]); err != nil {
					failf("Error writing the private note: %v\n", err)
					return
				}
				fmt.Printf("Added private note to task %d (kept on this machine, never shared)\n", id)
				return
			}

			addNote(t, args[1])

			if err := writeTaskChecked(t, taskPath); err != nil {
				failf("Error updating task: %v\n", err)
				return
			}

			if err := verifyNoteWritten(taskPath, args[1]); err != nil {
				failf("Error: %v\n", err)
				return
			}

			fmt.Printf("Added note to task %d\n", id)
		},
	}
	cmd.Flags().BoolVar(&private, "private", false, "keep the note off the ticket, in tasks/private/notes/ (sharing scopes)")
	cmd.AddCommand(newNoteLsCmd())
	cmd.AddCommand(newNoteRmCmd())
	return cmd
}

// parseNotes returns the ## Notes list items (text after "- "), in file order.
func parseNotes(body string) []string {
	_, section, _, found := splitSection(body, "## Notes")
	if !found {
		return nil
	}
	var items []string
	for _, line := range strings.Split(section, "\n") {
		if m := noteItemRe.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			items = append(items, m[1])
		}
	}
	return items
}

func newNoteLsCmd() *cobra.Command {
	var private bool
	cmd := &cobra.Command{
		Use:     "ls [id]",
		Aliases: []string{"list"},
		Short:   "List a task's notes with indices",
		Args:    cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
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
			t, err := loadTask(taskPath)
			if err != nil {
				failf("Error parsing task: %v\n", err)
				return
			}
			notes := parseNotes(t.Body)
			if private {
				root, key, err := privateNotesFor(t, false)
				if err != nil {
					failf("Error: %v\n", err)
					return
				}
				notes = readPrivateNotes(root, key)
			}
			if len(notes) == 0 {
				fmt.Println("No notes found.")
				return
			}
			for i, n := range notes {
				fmt.Printf("%d. %s\n", i+1, n)
			}
		},
	}
	cmd.Flags().BoolVar(&private, "private", false, "list the ticket's private notes instead")
	return cmd
}

func newNoteRmCmd() *cobra.Command {
	var private bool
	cmd := &cobra.Command{
		Use:     "rm [id] [index]",
		Aliases: []string{"remove"},
		Short:   "Remove a note by index (see `pin note ls <id>`)",
		Args:    cobra.ExactArgs(2),
		Run: func(cmd *cobra.Command, args []string) {
			id, err := resolveTaskRef(args[0])
			if err != nil {
				failf("Invalid task ID: %v\n", err)
				return
			}
			index, err := strconv.Atoi(args[1])
			if err != nil || index < 1 {
				failf("Invalid note index: %s (must be 1 or greater)\n", args[1])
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
			t, err := loadTask(taskPath)
			if err != nil {
				failf("Error parsing task: %v\n", err)
				return
			}
			if private {
				root, key, err := privateNotesFor(t, false)
				if err != nil {
					failf("Error: %v\n", err)
					return
				}
				removed, err := removePrivateNote(root, key, index)
				if err != nil {
					failf("Error: %v\n", err)
					return
				}
				fmt.Printf("Removed private note %d from task %d: %s\n", index, id, removed)
				return
			}
			newBody, removed, err := removeNoteItem(t.Body, index)
			if err != nil {
				failf("Error: %v\n", err)
				return
			}
			t.Body = newBody
			t.UpdatedAt = time.Now()
			if err := t.Write(taskPath); err != nil {
				failf("Error updating task: %v\n", err)
				return
			}
			fmt.Printf("Removed note %d from task %d: %s\n", index, id, redactSecrets(removed))
		},
	}
	cmd.Flags().BoolVar(&private, "private", false, "remove one of the ticket's private notes instead")
	return cmd
}

// removeNoteItem drops the nth "- " item from ## Notes. It also drops any
// indented continuation lines belonging to that item (a wrapped multi-line
// note), stopping at the next "- " item, a blank line, or a new heading.
// Returns the new body, the removed item's text, and any error.
func removeNoteItem(body string, targetIndex int) (string, string, error) {
	before, section, after, found := splitSection(body, "## Notes")
	if !found {
		return "", "", fmt.Errorf("no ## Notes section found")
	}

	lines := strings.Split(section, "\n")
	itemIndex := 0
	removedText := ""
	start, end := -1, -1

	for i, line := range lines {
		if m := noteItemRe.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			itemIndex++
			if itemIndex == targetIndex {
				removedText = m[1]
				start = i
				// consume continuation lines (indented, non-item, non-heading)
				end = i + 1
				for end < len(lines) {
					t := lines[end]
					trimmed := strings.TrimSpace(t)
					if trimmed == "" || strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "## ") {
						break
					}
					if t != strings.TrimLeft(t, " \t") { // indented continuation
						end++
						continue
					}
					break
				}
				break
			}
		}
	}

	if start == -1 {
		return "", "", fmt.Errorf("note index %d not found (found %d notes)", targetIndex, itemIndex)
	}

	lines = append(lines[:start], lines[end:]...)
	newSection := strings.Join(lines, "\n")
	// the last note takes the heading with it: a bare "## Notes" is a
	// section that says nothing (pin #51)
	rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(newSection), "## Notes"))
	if rest == "" {
		newSection = ""
	}
	newBody := joinBlocks(before, newSection, after)
	return newBody, removedText, nil
}

// verifyNoteWritten re-reads the task after a note write. It fails when the
// note did not survive, and when a Syncthing conflict copy now sits beside the
// task: that means a concurrent writer's note was just lost, even if ours is
// present (pin #75).
func verifyNoteWritten(path, message string) error {
	t, err := loadTask(path)
	if err != nil {
		return fmt.Errorf("the note was written but the task would not re-read: %v", err)
	}
	if !strings.Contains(t.Body, ": "+message) {
		return fmt.Errorf("the note did not survive a re-read of %s; another writer may have replaced the file. Check with `pin note ls` and write it again", path)
	}
	if conflicts := syncConflicts(path); len(conflicts) > 0 {
		return conflictError(t.ID, conflicts)
	}
	return nil
}
