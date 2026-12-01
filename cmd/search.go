package cmd

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"punchlist/task"
	"strings"

	"github.com/spf13/cobra"
)

// create the search command
func newSearchCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "search [path] <query>",
		Short: "Search tasks by text",
		Long:  "Search tasks by text across frontmatter, title, and body/notes (excluding logs).",
		Run: func(cmd *cobra.Command, args []string) {
			stateCatalog, err := loadStateCatalog()
			if err != nil {
				failf("Error loading state config: %v\n", err)
				return
			}
			// read filter and sort flags
			lsPriority, _ := cmd.Flags().GetInt("pri")
			lsTags, _ := cmd.Flags().GetStringSlice("tag")
			lsOrder, _ := cmd.Flags().GetString("order")
			lsReverse, _ := cmd.Flags().GetBool("reverse")
			lsState, _ := cmd.Flags().GetString("state")
			lsStatus, _ := cmd.Flags().GetString("status")
			jsonOutput, _ := cmd.Flags().GetBool("json")
			lsChunk, _ := cmd.Flags().GetInt("chunk")
			lsPage, _ := cmd.Flags().GetInt("page")
			lsLimit, _ := cmd.Flags().GetInt("limit")

			if lsLimit < 0 {
				failf("Error: --limit must be >= 0\n")
				return
			}
			if lsChunk < 0 {
				failf("Error: --chunk must be >= 0\n")
				return
			}
			if lsLimit > 0 && lsChunk > 0 && lsLimit != lsChunk {
				failf("Error: --limit and --chunk both set with different values (use one)\n")
				return
			}
			if lsChunk == 0 && lsLimit > 0 {
				lsChunk = lsLimit
			}
			if lsPage < 1 {
				failf("Error: --page must be >= 1\n")
				return
			}
			if lsChunk == 0 && lsPage > 1 {
				failf("Error: --page requires --chunk or --limit\n")
				return
			}

			targetPath, remainingArgs := extractTargetPath(args)
			if len(remainingArgs) == 0 {
				failf("Error: search query required\n")
				return
			}
			query := strings.Join(remainingArgs, " ")
			query = strings.TrimSpace(query)
			if query == "" {
				failf("Error: search query required\n")
				return
			}
			queryLower := strings.ToLower(query)

			// scan tasks directory
			var tasksPath string
			if targetPath != "" {
				root, err := punchlistRootFromPath(targetPath)
				if err != nil {
					if printNotPunchlistError(err) {
						return
					}
					failf("Error locating tasks: %v\n", err)
					return
				}
				tasksPath = filepath.Join(root, "tasks")
			} else {
				tasksPath, err = tasksDir()
				if err != nil {
					if printNotPunchlistError(err) {
						return
					}
					failf("Error locating tasks: %v\n", err)
					return
				}
			}
			if _, err := os.Stat(tasksPath); os.IsNotExist(err) {
				fmt.Println("No tasks found.")
				return
			}

			// parse optional state filter (flag only for search)
			stateToken := lsState
			if stateToken == "" {
				stateToken = lsStatus
			} else if lsStatus != "" && !strings.EqualFold(lsState, lsStatus) {
				failf("Error: state provided twice (use either --state or --status)\n")
				return
			}
			filterToken := strings.TrimSpace(stateToken)

			// load tasks and apply filters
			var tasks []*task.Task

			err = filepath.WalkDir(tasksPath, func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if !d.IsDir() && strings.HasSuffix(d.Name(), ".md") && !shadowedByPrivate(tasksPath, path) {
					t, err := loadTask(path)
					if err != nil {
						fmt.Fprintf(os.Stderr, "Error parsing task file %s: %v\n", path, err)
						return nil // continue walking
					}

					if filterToken != "" && !compareState(stateCatalog, t.State, filterToken) {
						return nil
					}
					if lsPriority != 0 && t.Priority != lsPriority {
						return nil
					}

					if len(lsTags) > 0 {
						tagMatch := false
						for _, tag := range lsTags {
							for _, taskTag := range t.Tags {
								if tag == taskTag {
									tagMatch = true
									break
								}
							}
							if tagMatch {
								break
							}
						}
						if !tagMatch {
							return nil
						}
					}

					content, err := os.ReadFile(path)
					if err != nil {
						fmt.Fprintf(os.Stderr, "Error reading task file %s: %v\n", path, err)
						return nil
					}
					frontmatter, body := splitFrontmatterAndBody(string(content))
					body = removeLogSection(body)
					searchable := strings.Join([]string{frontmatter, t.Title, body}, "\n")

					if !strings.Contains(strings.ToLower(searchable), queryLower) {
						return nil
					}

					tasks = append(tasks, t)
				}
				return nil
			})

			if err != nil {
				failf("Error searching tasks: %v\n", err)
				return
			}

			if len(tasks) == 0 {
				fmt.Println("No matches found.")
				return
			}

			// order results
			sortTasks(tasks, lsOrder, lsReverse, stateCatalog)
			tasks = paginateTasks(tasks, lsChunk, lsPage)

			if len(tasks) == 0 {
				fmt.Println("No matches found.")
				return
			}

			if jsonOutput {
				if err := marshalTaskList(tasks); err != nil {
					failf("Error encoding JSON: %v\n", err)
				}
				return
			}

			// print aligned ids
			idWidth := maxIDWidth(tasks)
			configWidth := loadIDWidth()
			if configWidth > idWidth {
				idWidth = configWidth
			}
			titleMaxLen := loadLsTitleMaxLen()
			shouldGroupByState := filterToken == "" &&
				strings.ToLower(strings.TrimSpace(lsOrder)) != "id"
			var lastState string
			for _, t := range tasks {
				displayState := canonicalizeState(stateCatalog, t.State)
				if shouldGroupByState && lastState != "" && displayState != lastState {
					fmt.Println(stateSeparatorLine)
				}
				displayTitle := truncateWithEllipsis(t.Title, titleMaxLen)
				lineParts := []string{
					fmt.Sprintf("%*d", idWidth, t.ID),
					displayState,
					displayTitle,
				}
				if t.Priority > 0 {
					lineParts = append(lineParts, fmt.Sprintf("pri:%d", t.Priority))
				}
				if t.Due != nil {
					lineParts = append(lineParts, fmt.Sprintf("due:%s", formatDueDate(t.Due)))
				}
				if len(t.Tags) > 0 {
					lineParts = append(lineParts, fmt.Sprintf("{%s}", strings.Join(t.Tags, ",")))
				}
				fmt.Printf("%s\n", stripControl(strings.Join(lineParts, " ")))
				lastState = displayState
			}
		},
	}

	cmd.Flags().Int("pri", 0, "Filter by priority")
	cmd.Flags().StringSlice("tag", []string{}, "Filter by tag (can be used multiple times)")
	cmd.Flags().String("state", "", "Filter by state")
	cmd.Flags().String("status", "", "Alias for --state")
	cmd.Flags().String("order", "state", "Order by state, id, priority, or date")
	cmd.Flags().Bool("reverse", false, "Reverse sort order")
	cmd.Flags().Int("limit", 0, "Limit output to N tasks (0 means all)")
	cmd.Flags().Int("chunk", 0, "Alias for --limit")
	cmd.Flags().Int("page", 1, "1-based page number when using --limit")
	cmd.Flags().Bool("json", false, "Output as JSON")

	return cmd
}

const searchFrontmatterSeparator = "---"

func splitFrontmatterAndBody(content string) (string, string) {
	lines := strings.Split(content, "\n")
	if len(lines) == 0 {
		return "", ""
	}
	if strings.TrimSpace(lines[0]) != searchFrontmatterSeparator {
		return "", content
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == searchFrontmatterSeparator {
			frontmatter := strings.Join(lines[1:i], "\n")
			body := strings.Join(lines[i+1:], "\n")
			return frontmatter, body
		}
	}
	return "", content
}

func removeLogSection(body string) string {
	before, _, after, found := splitSection(body, "## Log")
	if !found {
		return body
	}
	return joinBlocks(before, after)
}
