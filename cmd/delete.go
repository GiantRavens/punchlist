package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// create the delete command
func newDeleteCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "del [id]",
		Aliases: []string{"rm", "delete"},
		Short:   "Move a task to the trash",
		Args:    cobra.MinimumNArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			// parse one or many ids
			ids, err := parseTaskIDs(args)
			if err != nil {
				failf("Invalid task IDs: %v\n", err)
				return
			}
			deleteTasks(ids)
		},
	}
}

// delete multiple tasks, reporting errors per id
func deleteTasks(ids []int) {
	for _, id := range ids {
		if err := deleteTaskSingle(id); err != nil {
			if printNotPunchlistError(err) {
				return
			}
			failf("Error deleting task %d: %v\n", id, err)
		}
	}
}

// delete a single task by moving it to trash
func deleteTaskSingle(id int) error {
	taskPath, err := findTaskFile(id)
	if err != nil {
		return err
	}

	trashPath, err := trashDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(trashPath, 0755); err != nil {
		return fmt.Errorf("failed to create trash directory: %w", err)
	}

	destPath := filepath.Join(trashPath, filepath.Base(taskPath))
	if _, err := os.Stat(destPath); err == nil {
		destPath = uniqueTrashPath(destPath)
	}

	// one ticket in two places (pin #72): trashing the private copy leaves
	// the tracked one, which the person should hear about
	leftover := ""
	if root, rootErr := punchlistRoot(); rootErr == nil {
		for shared, private := range privateTwins(root) {
			if private == taskPath {
				if rel, relErr := filepath.Rel(root, shared); relErr == nil {
					leftover = filepath.ToSlash(rel)
				}
			}
		}
	}
	if err := os.Rename(taskPath, destPath); err != nil {
		return fmt.Errorf("failed to move task to trash: %w", err)
	}

	fmt.Printf("Moved task %d to %s\n", id, destPath)
	if leftover != "" {
		fmt.Fprintf(os.Stderr, "Warning: that was the private copy. %s is still tracked on this branch and is the ticket here now, as it was before it went private. To remove it here too: git rm it and commit.\n", leftover)
	}
	return nil
}

// avoid name collisions in the trash directory
func uniqueTrashPath(destPath string) string {
	ext := filepath.Ext(destPath)
	base := strings.TrimSuffix(filepath.Base(destPath), ext)
	dir := filepath.Dir(destPath)
	stamp := time.Now().Unix()
	return filepath.Join(dir, fmt.Sprintf("%s-%d%s", base, stamp, ext))
}
