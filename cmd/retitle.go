package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"punchlist/config"

	"github.com/spf13/cobra"
)

// `pin retitle` (pin #53). A title is in three places: the frontmatter, the
// H1 of the body, and the file name. Changing it by hand means all three,
// and before this command a ticket whose scope had moved was re-filed
// instead. It is also the way out when the credential scan flags a title.

// setH1 replaces the body's first top-level heading, or adds one.
func setH1(body, title string) string {
	lines := strings.Split(body, "\n")
	inFence := false
	for i, line := range lines {
		if fenceLine(line) {
			inFence = !inFence
		}
		if inFence {
			continue
		}
		if strings.HasPrefix(line, "## ") {
			break // sections begin: there was no H1 above them
		}
		if strings.HasPrefix(line, "# ") {
			lines[i] = "# " + title
			return strings.Join(lines, "\n")
		}
	}
	return joinBlocks("# "+title, body)
}

// retitledPath is the file name a ticket takes with a new title: what leads
// the name (its number or its key) stays, the slug follows the title.
func retitledPath(path, title string) string {
	dir, base := filepath.Split(path)
	lead, _, found := strings.Cut(strings.TrimSuffix(base, ".md"), "-")
	if !found {
		return path
	}
	slug := slugify(redactSecrets(title))
	if slug == "" {
		return path
	}
	return filepath.Join(dir, lead+"-"+slug+".md")
}

func newRetitleCmd() *cobra.Command {
	var keepFile bool
	cmd := &cobra.Command{
		Use:   "retitle [id] [new title]",
		Short: "Change a ticket's title: frontmatter, heading and file name together",
		Long: "Gives a ticket a new title. The frontmatter title, the H1 of the body and the file name are\n" +
			"changed together, and the change is logged with the old title. The ticket keeps its number,\n" +
			"its key, and everything else.\n\n" +
			"The file is renamed to match (its leading number or key stays), so in a git repo the next\n" +
			"commit shows a rename. --keep-file leaves the file name alone.",
		Args: cobra.ExactArgs(2),
		Run: func(cmd *cobra.Command, args []string) {
			id, err := resolveTaskRef(args[0])
			if err != nil {
				failf("Invalid task ID: %v\n", err)
				return
			}
			full := strings.TrimSpace(args[1])
			if full == "" || strings.ContainsAny(full, "\n\r") {
				failf("A title is one line of text\n")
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
			if t.ParsedLeniently {
				failf("Task %d has frontmatter that is not valid YAML; rewriting it would drop lists. Repair it first (`pin doctor` says how)\n", id)
				return
			}
			cfg, _ := config.LoadConfig()
			title := truncateWithEllipsis(full, titleMaxLenFromConfig(cfg))
			old := t.Title
			newPath := taskPath
			if !keepFile {
				newPath = retitledPath(taskPath, title)
			}
			if title == old && newPath == taskPath && strings.Contains(t.Body, "# "+full) {
				fmt.Printf("Task %d already has that title\n", id)
				return
			}
			if newPath != taskPath {
				if _, err := os.Lstat(newPath); err == nil {
					failf("Cannot rename: %s already exists. Use --keep-file, or pick another title\n", newPath)
					return
				}
			}

			t.Title = title
			t.Body = setH1(t.Body, full)
			if title != old {
				// the old title is quoted with what the scan flags masked: a
				// retitle is how a credential leaves a title, and it must
				// not be copied into the log on its way out
				addLog(t, fmt.Sprintf("Title changed from %q to %q", redactSecrets(old), title))
			} else {
				addLog(t, "Title heading and file name brought in line with the title")
			}

			// The scan judges the ticket as it will be, against the file as it
			// is: taking a credential out of a title must pass, putting one
			// in must not.
			warning, err := secretVerdict(t, taskPath, false)
			if err != nil {
				failf("%v\n", err)
				return
			}
			// write under the old name first: if the rename then fails the
			// ticket is whole, under its old name, with its new title
			if err := t.Write(taskPath); err != nil {
				failf("Error updating task: %v\n", err)
				return
			}
			if newPath != taskPath {
				if err := os.Rename(taskPath, newPath); err != nil {
					failf("The title was changed, but the file could not be renamed: %v\n", err)
					return
				}
				resetKeyScanCache()
			}
			if warning != "" {
				fmt.Fprintln(os.Stderr, warning)
			}
			fmt.Println(stripControl(fmt.Sprintf("Task %d retitled: %s", id, redactSecrets(title))))
			if newPath != taskPath {
				fmt.Printf("File: %s\n", newPath)
			}
		},
	}
	cmd.Flags().BoolVar(&keepFile, "keep-file", false, "leave the file name as it is")
	return cmd
}
