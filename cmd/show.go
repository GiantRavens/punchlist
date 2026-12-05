package cmd

import (
	"fmt"
	"path/filepath"
	"punchlist/task"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// create the show command
func newShowCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "show [id]",
		Short: "Show a task in detail",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			// parse id and load task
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

			jsonOutput, _ := cmd.Flags().GetBool("json")
			if jsonOutput {
				acceptance := parseAcceptance(t.Body)
				if err := marshalTaskShow(t, acceptance); err != nil {
					failf("Error encoding JSON: %v\n", err)
				}
				return
			}

			// print task details
			fmt.Printf("ID: %d\n", t.ID)
			if t.Key != "" {
				fmt.Printf("Key: %s\n", t.Key)
				if t.LegacyID > 0 {
					fmt.Printf("Legacy number: %d\n", t.LegacyID)
				}
			}
			if t.Assignee != "" {
				fmt.Printf("Assignee: %s\n", stripControl(t.Assignee))
			}
			if t.Originator != "" {
				fmt.Printf("Originator: %s\n", stripControl(t.Originator))
			}
			if t.Component != "" {
				fmt.Printf("Component: %s\n", stripControl(t.Component))
			}
			if t.Milestone != "" {
				fmt.Printf("Milestone: %s\n", stripControl(t.Milestone))
			}
			if t.DuplicateOf != "" {
				fmt.Printf("Duplicate of: %s\n", stripControl(t.DuplicateOf))
			}
			if kids := duplicatesOf(t); len(kids) > 0 {
				ids := make([]string, len(kids))
				for i, k := range kids {
					ids[i] = fmt.Sprint(k.ID)
				}
				fmt.Printf("Duplicates: %d (%s)\n", len(kids), strings.Join(ids, ", "))
			}
			if t.Resolution != "" {
				if m := task.ResolutionMeaning(t.Resolution); m != "" {
					fmt.Printf("Resolution: %s (%s)\n", stripControl(t.Resolution), m)
				} else {
					fmt.Printf("Resolution: %s\n", stripControl(t.Resolution))
				}
			}
			if vis := scopeVisibility(); vis != nil {
				fmt.Printf("Visibility: %s\n", vis(t.Path))
			}
			fmt.Printf("Title: %s\n", stripControl(t.Title))
			fmt.Printf("State: %s\n", stripControl(string(t.State)))
			fmt.Printf("Priority: %d\n", t.Priority)
			fmt.Printf("Due: %s\n", formatOptionalTime(t.Due))
			fmt.Printf("Tags: %s\n", stripControl(formatList(t.Tags)))
			fmt.Printf("Created: %s\n", t.CreatedAt.Format(time.RFC3339))
			fmt.Printf("Updated: %s\n", t.UpdatedAt.Format(time.RFC3339))
			fmt.Printf("Started: %s\n", formatOptionalTime(t.StartedAt))
			fmt.Printf("Completed: %s\n", formatOptionalTime(t.CompletedAt))
			fmt.Printf("External refs: %s\n", stripControl(formatList(t.ExternalRefs)))
			if len(t.DepNumbers) > 0 {
				depStrs := make([]string, len(t.DepNumbers))
				for i, d := range t.DepNumbers {
					depStrs[i] = strconv.Itoa(d)
				}
				fmt.Printf("Depends on: %s\n", strings.Join(depStrs, ", "))
			}
			if root, rootErr := punchlistRoot(); rootErr == nil {
				tickets := scopeTickets(root)
				if t.From != "" {
					fmt.Printf("From: %s\n", stripControl(describeFrom(tickets, t.From)))
				}
				if spawned := spawnedBy(tickets, t); len(spawned) > 0 {
					refs := make([]string, len(spawned))
					for i, s := range spawned {
						refs[i] = strconv.Itoa(s.ID)
					}
					fmt.Printf("Spawned: %s\n", strings.Join(refs, ", "))
				}
			}
			if len(t.Meta) > 0 {
				fmt.Printf("Meta:\n")
				for k, v := range t.Meta {
					fmt.Printf("  %s: %v\n", k, v)
				}
			}
			fmt.Printf("Path: %s\n", filepath.Clean(taskPath))

			if t.Body != "" {
				fmt.Printf("\n-------\n%s\n", stripControl(t.Body))
			}
			if vis := scopeVisibility(); vis != nil {
				if root, err := punchlistRoot(); err == nil {
					if notes := readPrivateNotes(root, t.Key); len(notes) > 0 {
						fmt.Printf("\n-------\nPrivate notes (kept on this machine, never shared)\n\n")
						for _, n := range notes {
							fmt.Printf("- %s\n", stripControl(n))
						}
					}
				}
			}
		},
	}

	cmd.Flags().Bool("json", false, "Output as JSON")

	return cmd
}

// render optional timestamps consistently
func formatOptionalTime(t *time.Time) string {
	if t == nil {
		return "n/a"
	}
	return t.Format(time.RFC3339)
}

// format string slices for display
func formatList(items []string) string {
	if len(items) == 0 {
		return "-"
	}
	return strings.Join(items, ",")
}
