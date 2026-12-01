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

// titleHeading finds the body's title: a "# " line that is the first thing
// in it. A "# " line further down, under a description, is the author's own
// heading and not the title.
func titleHeading(body string) (index int, lines []string) {
	lines = strings.Split(body, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.HasPrefix(line, "# ") {
			return i, lines
		}
		break
	}
	return -1, lines
}

// setH1 replaces the body's title heading, or puts one on top.
func setH1(body, title string) string {
	if i, lines := titleHeading(body); i >= 0 {
		lines[i] = "# " + title
		return strings.Join(lines, "\n")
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
	var keepFile, renameFile bool
	cmd := &cobra.Command{
		Use:   "retitle [id] [new title]",
		Short: "Change a ticket's title: frontmatter, heading and file name together",
		Long: "Gives a ticket a new title. The frontmatter title, the H1 of the body and the file name are\n" +
			"changed together, and the change is logged with the old title. The ticket keeps its number,\n" +
			"its key, and everything else.\n\n" +
			"The file is renamed to match (its leading number or key stays), except for a ticket that\n" +
			"travels with the repo: there the file keeps its name. git follows a ticket by its path, and a\n" +
			"rename on one branch with an edit on another leaves the ticket in two files. --rename-file\n" +
			"renames it anyway (do it when nobody else has the ticket open on a branch); --keep-file never\n" +
			"renames.",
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
			if keepFile && renameFile {
				failf("--keep-file and --rename-file cannot both be given\n")
				return
			}
			newPath := taskPath
			stays := travels(taskPath) && !renameFile
			if !keepFile && !stays {
				newPath = retitledPath(taskPath, title)
			}
			headed := false
			if i, lines := titleHeading(t.Body); i >= 0 {
				headed = lines[i] == "# "+full
			}
			if title == old && newPath == taskPath && headed {
				fmt.Printf("Task %d already has that title\n", id)
				return
			}
			if newPath != taskPath && !strings.EqualFold(newPath, taskPath) {
				// (a name that differs only in case is this same file on a
				// disk that ignores case)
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
				// the new one too: on a private ticket a title may be given
				// a credential (with a warning), and the log must not keep
				// it after a later retitle takes it out
				addLog(t, fmt.Sprintf("Title changed from %q to %q", redactSecrets(old), redactSecrets(title)))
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
			} else if stays && retitledPath(taskPath, title) != taskPath {
				fmt.Println("The file keeps its name: the ticket travels with the repo, and git follows it by path (--rename-file to rename it anyway).")
			}
		},
	}
	cmd.Flags().BoolVar(&keepFile, "keep-file", false, "leave the file name as it is")
	cmd.Flags().BoolVar(&renameFile, "rename-file", false, "rename the file of a ticket that travels with the repo too")
	return cmd
}
