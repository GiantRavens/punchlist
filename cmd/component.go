package cmd

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"punchlist/config"
	"punchlist/task"

	"github.com/spf13/cobra"
)

// A component says whose area a ticket is in, as a path: forge/kernel. Radar
// filed every problem into one ("AppKit / NSTableView") and that is what
// routed it to the person who owned the code. A scope may name an owner for a
// component in its config, and a ticket filed there starts assigned to them:
//
//	components:
//	  forge: skip
//	  forge/kernel: agent:kernel
//
// The longest matching path wins, so forge/kernel/hangar goes to agent:kernel.

// cleanComponent reads a typed component path; none or "" clears it.
func cleanComponent(s string) (string, error) {
	v := strings.TrimSpace(s)
	switch strings.ToLower(v) {
	case "", "none", "clear":
		return "", nil
	}
	parts := strings.Split(v, "/")
	for i, p := range parts {
		parts[i] = strings.TrimSpace(p)
		if parts[i] == "" || strings.ContainsAny(parts[i], "\n\r:{}[],#\"' ") {
			return "", fmt.Errorf("invalid component %q: a path of plain words joined by slashes (forge/kernel)", s)
		}
	}
	if len(v) > 80 {
		return "", fmt.Errorf("invalid component %q: too long", s)
	}
	return strings.Join(parts, "/"), nil
}

// inComponent reports whether a ticket's component is want or below it.
func inComponent(have, want string) bool {
	have, want = strings.ToLower(have), strings.ToLower(want)
	return have == want || strings.HasPrefix(have, want+"/")
}

// componentOwner is the owner the scope names for a component: the longest
// configured path that holds it.
func componentOwner(component string) string {
	if component == "" {
		return ""
	}
	cfg, err := config.LoadConfig()
	if err != nil || cfg == nil {
		return ""
	}
	best, owner := -1, ""
	for path, who := range cfg.Components {
		if inComponent(component, strings.Trim(path, "/ ")) && len(path) > best && strings.TrimSpace(who) != "" {
			best, owner = len(path), strings.TrimSpace(who)
		}
	}
	return owner
}

func newComponentCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "component [id ...] [path]",
		Aliases: []string{"comp"},
		Short:   "Set the component on one or more tasks: whose area it is (none clears it)",
		Long: "Set the component on one or more tasks.\n\n" +
			"A component is a path that says whose area a task is in: forge/kernel.\n\n" +
			"  pin todo \"sweep exits zero on error\" comp:forge/kernel\n" +
			"  pin component 12 13 forge/kernel\n  pin ls --component forge        everything under forge\n  pin components\n\n" +
			"A scope may name owners under \"components:\" in .punchlist/config.yaml. A task filed in an\n" +
			"owned component starts assigned to its owner, and moving an unassigned task there assigns it.",
		Args: cobra.MinimumNArgs(2),
		Run: func(cmd *cobra.Command, args []string) {
			name, err := cleanComponent(args[len(args)-1])
			if err != nil {
				failf("%s\n", capitalizeFirst(err.Error()))
				return
			}
			eachTask(args[:len(args)-1], func(t *task.Task) (string, error) {
				prev := t.Component
				if prev == name {
					return "", fmt.Errorf("component unchanged")
				}
				t.Component = name
				msg := "component set to " + name
				switch {
				case name == "":
					msg = fmt.Sprintf("component cleared (was %s)", prev)
				case prev != "":
					msg = fmt.Sprintf("component changed from %s to %s", prev, name)
				}
				addLog(t, msg)
				if owner := componentOwner(name); owner != "" && t.Assignee == "" {
					assignTask(t, owner)
					msg += ", assigned to its owner " + owner
				}
				return msg, nil
			})
		},
	}
}

type componentCount struct {
	Component  string `json:"component"`
	Owner      string `json:"owner,omitempty"`
	Open       int    `json:"open"`
	Closed     int    `json:"closed"`
	Unscreened int    `json:"unscreened"`
}

func newComponentsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "components",
		Short: "Show each component with its owner and its open, closed and unscreened counts",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			tasksPath, err := tasksDir()
			if err != nil {
				if printNotPunchlistError(err) {
					return
				}
				failf("Error: %v\n", err)
				return
			}
			catalog, err := loadStateCatalog()
			if err != nil {
				failf("Error loading state config: %v\n", err)
				return
			}
			by := map[string]*componentCount{}
			for _, t := range buildTaskMap(tasksPath) {
				c := by[t.Component]
				if c == nil {
					c = &componentCount{Component: t.Component, Owner: componentOwner(t.Component)}
					by[t.Component] = c
				}
				switch stateRole(catalog, t.State) {
				case "DONE", "NOTDO":
					c.Closed++
				case "TODO", "BEGUN", "BLOCKED", "PROPOSED", "VERIFY":
					c.Open++
					if isUnscreened(catalog, t) {
						c.Unscreened++
					}
				}
			}
			counts := make([]componentCount, 0, len(by))
			for _, c := range by {
				counts = append(counts, *c)
			}
			sort.Slice(counts, func(i, j int) bool {
				if (counts[i].Component == "") != (counts[j].Component == "") {
					return counts[j].Component == ""
				}
				return counts[i].Component < counts[j].Component
			})
			if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
				out, _ := json.MarshalIndent(counts, "", "  ")
				fmt.Println(string(out))
				return
			}
			if len(counts) == 0 || (len(counts) == 1 && counts[0].Component == "") {
				fmt.Println("No task has a component. Set one with: pin component ID PATH")
				return
			}
			width := len("component")
			for _, c := range counts {
				if len(c.Component) > width {
					width = len(c.Component)
				}
			}
			fmt.Printf("%-*s  %5s %6s %10s  %s\n", width, "component", "open", "closed", "unscreened", "owner")
			for _, c := range counts {
				name, owner := c.Component, c.Owner
				if name == "" {
					name = "(none)"
				}
				if owner == "" {
					owner = "-"
				}
				fmt.Println(stripControl(fmt.Sprintf("%-*s  %5d %6d %10d  %s", width, name, c.Open, c.Closed, c.Unscreened, owner)))
			}
		},
	}
	cmd.Flags().Bool("json", false, "Print the counts as JSON")
	return cmd
}
