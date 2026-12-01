package cmd

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

// pin keys reports and switches key minting for the scope. Minting is a
// per-scope switch (keys_since in .punchlist/collab.yaml) because a pin older than 1.4.0 strips the key field when
// it rewrites a task, so the scope's owner decides when every writer is new
// enough.
func newKeysCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "keys",
		Short: "Show whether new tasks in this scope are born with a key",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			root, err := punchlistRoot()
			if err != nil {
				if printNotPunchlistError(err) {
					return
				}
				failf("Error locating scope: %v\n", err)
				return
			}
			tasksPath := filepath.Join(root, "tasks")
			total := 0
			_ = filepath.WalkDir(tasksPath, func(path string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() && strings.HasSuffix(d.Name(), ".md") {
					total++
				}
				return nil
			})
			keyed := len(scanKeys(tasksPath))
			state := "off"
			if keysEnabled(root) {
				state = "on"
				if at := keysBeganAt(root); !at.IsZero() {
					state += " since " + at.Format("2006-01-02")
				}
			}
			fmt.Printf("Key minting: %s\n", state)
			if localNumbersOn(root) {
				fmt.Println("Numbers: local (new tasks are named by key; each checkout numbers them itself)")
			} else {
				fmt.Println("Numbers: shared (new tasks are named NNN-slug.md from one counter)")
			}
			fmt.Printf("Tasks with a key: %d of %d\n", keyed, total)
			if !keysEnabled(root) {
				fmt.Println("Turn on with `pin keys on` once every host that writes this scope runs pin 1.4.0 or later.")
			}
		},
	}
	cmd.AddCommand(newKeysSwitchCmd("on", true), newKeysSwitchCmd("off", false), newKeysLocalCmd())
	return cmd
}

func newKeysSwitchCmd(name string, enable bool) *cobra.Command {
	short := "Stop minting keys for new tasks (existing keys are kept)"
	if enable {
		short = "Mint a key for every new task in this scope"
	}
	return &cobra.Command{
		Use:   name,
		Short: short,
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			root, err := punchlistRoot()
			if err != nil {
				if printNotPunchlistError(err) {
					return
				}
				failf("Error locating scope: %v\n", err)
				return
			}
			if err := setKeysEnabled(root, enable); err != nil {
				failf("Error switching keys: %v\n", err)
				return
			}
			if !enable {
				fmt.Println("Key minting is off. Existing keys are kept and still resolve.")
				return
			}
			fmt.Println("Key minting is on: new tasks are born with a key.")
			fmt.Println("A pin older than 1.4.0 strips the key when it rewrites a task and creates")
			fmt.Println("tasks without one. Upgrade every host that writes this scope first.")
			fmt.Println("`pin doctor` reports key_missing if an older pin is still writing here.")
		},
	}
}

// pin keys local switches a scope to local numbers: new tasks are named by
// key, and the number a person types belongs to their checkout.
func newKeysLocalCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "local",
		Short: "Name new tasks by key and number them per checkout (for scopes shared by git)",
		Long: "After this, a new task's file is <key>-<slug>.md and holds no number. Each checkout numbers the\n" +
			"tasks it sees in .punchlist/local/index, which is never committed, so two clones cannot mint\n" +
			"the same number. Existing NNN-slug.md tasks keep their numbers. Use the key, not the number,\n" +
			"anywhere another contributor will read it. `pin share --init` turns this on by itself.\n\n" +
			"Anything that reads task files directly (not through pin) must cope with files that have no id.",
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			root, err := punchlistRoot()
			if err != nil {
				if printNotPunchlistError(err) {
					return
				}
				failf("Error locating scope: %v\n", err)
				return
			}
			// ignore lines first, so the index is never a commit candidate
			added, err := ensureLocalStateIgnored(root)
			if err != nil {
				failf("Error writing .gitignore: %v\n", err)
				return
			}
			if len(added) > 0 {
				fmt.Printf("Added to %s: %s\n", filepath.Join(root, ".gitignore"), strings.Join(added, "  "))
			}
			if err := setLocalNumbers(root); err != nil {
				failf("Error: %v\n", err)
				return
			}
			fmt.Println("Local numbers are on: new tasks are named by key and numbered by each checkout.")
			fmt.Println("Existing tasks keep their numbers. Quote keys, not numbers, in commits and shared text.")
			fmt.Println("Tools that read task files directly (not through pin or its --json) will not see a number")
			fmt.Println("on new tasks. Check them before relying on this scope: see the README, \"Sharing tickets\".")
		},
	}
}
