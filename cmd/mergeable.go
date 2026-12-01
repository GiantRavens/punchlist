package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"punchlist/task"
)

// `pin mergeable` (pin #71). The merge driver is a setting of each clone, so
// a forge merges tickets as plain text, and every change to a ticket moves
// updated_at: two branches that both touched one ticket conflict there
// whenever the first has merged. A tracked .gitattributes does not help;
// GitHub ignores even the built-in union driver (tried 2026-12-01).
//
// What can be done is to say so before the push: name the tickets this
// branch and the default branch have both changed since they parted, and
// the one command that settles them here, where the driver runs.

type mergeableTicket struct {
	Key   string `json:"key,omitempty"`
	ID    int    `json:"id,omitempty"`
	Title string `json:"title,omitempty"`
	Path  string `json:"path"`
}

type mergeableReply struct {
	Branch  string `json:"branch"`
	Default string `json:"default_branch"`
	// Against is the ref compared with: origin/<default> as of the last fetch.
	Against string            `json:"against"`
	Tickets []mergeableTicket `json:"tickets"`
	// Why says, when Tickets is empty for a reason other than "none", what
	// the reason was.
	Why string `json:"why,omitempty"`
}

// isTicketPath reports a path, relative to the work tree, that is a ticket
// that travels: an .md file directly in the tasks/ folder of a pin scope.
func isTicketPath(top, rel string) bool {
	if !strings.HasSuffix(strings.ToLower(rel), ".md") {
		return false
	}
	dir := filepath.ToSlash(filepath.Dir(rel))
	if dir != "tasks" && !strings.HasSuffix(dir, "/tasks") {
		return false
	}
	return isPinScopeDir(top, strings.TrimSuffix(strings.TrimSuffix(dir, "tasks"), "/"))
}

func changedPaths(top, from, to string) (map[string]bool, error) {
	out, err := git(top, "diff", "--name-only", "--no-renames", "-z", from, to)
	if err != nil {
		return nil, err
	}
	paths := map[string]bool{}
	for _, p := range strings.Split(out, "\x00") {
		if p != "" {
			paths[p] = true
		}
	}
	return paths, nil
}

// bothSidesChanged lists the tickets changed on this branch and on the
// default branch since the two parted.
func bothSidesChanged(top string) (mergeableReply, error) {
	reply := mergeableReply{Tickets: []mergeableTicket{}}
	branch, _ := git(top, "symbolic-ref", "-q", "--short", "HEAD")
	reply.Branch = branch
	def := defaultBranchName(top)
	reply.Default = def
	if def == "" {
		reply.Why = "this repository has no default branch pin can name"
		return reply, nil
	}
	against := "origin/" + def
	if _, err := git(top, "rev-parse", "-q", "--verify", "refs/remotes/"+against); err != nil {
		against = def
		if _, err := git(top, "rev-parse", "-q", "--verify", "refs/heads/"+def); err != nil {
			reply.Why = "there is no " + def + " branch here to compare with"
			return reply, nil
		}
	}
	reply.Against = against
	if branch == def && against == def {
		reply.Why = "this is the default branch"
		return reply, nil
	}
	base, err := git(top, "merge-base", "HEAD", against)
	if err != nil || base == "" {
		reply.Why = "this branch and " + against + " share no history"
		return reply, nil
	}
	theirs, err := changedPaths(top, base, against)
	if err != nil {
		return reply, err
	}
	if len(theirs) == 0 {
		return reply, nil // nothing has landed since this branch parted
	}
	ours, err := changedPaths(top, base, "HEAD")
	if err != nil {
		return reply, err
	}
	var paths []string
	for p := range ours {
		if theirs[p] && isTicketPath(top, p) {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	for _, p := range paths {
		mt := mergeableTicket{Path: p}
		if t, err := task.Parse(filepath.Join(top, filepath.FromSlash(p))); err == nil {
			mt.Key, mt.ID, mt.Title = t.Key, t.ID, t.Title
		}
		reply.Tickets = append(reply.Tickets, mt)
	}
	return reply, nil
}

func mergeableAdvice(reply mergeableReply) string {
	var b strings.Builder
	n := len(reply.Tickets)
	what := "tickets have"
	if n == 1 {
		what = "ticket has"
	}
	fmt.Fprintf(&b, "%d %s changed both on this branch and on %s since they parted:\n", n, what, reply.Against)
	for _, t := range reply.Tickets {
		name := t.Key
		if name == "" && t.ID > 0 {
			name = fmt.Sprintf("%d", t.ID)
		}
		if name == "" {
			name = t.Path
		}
		fmt.Fprintf(&b, "  %s  %s\n", name, redactSecrets(stripControl(t.Title)))
	}
	b.WriteString("A forge (GitHub, GitLab) merges tickets as plain text and will report a pull request from this branch as conflicting.\n")
	if mergeDriverInstalled() {
		fmt.Fprintf(&b, "Settle it here, where pin's merge driver runs:  git merge %s   then push.\n", reply.Against)
	} else {
		fmt.Fprintf(&b, "Settle it here:  pin hooks install   then  git merge %s   then push.\n", reply.Against)
		b.WriteString("(Without the hooks: git merge, then `pin resolve`, `git add` the tickets, and commit.)\n")
	}
	return b.String()
}

func newMergeableCmd() *cobra.Command {
	var jsonOut, hook bool
	cmd := &cobra.Command{
		Use:   "mergeable",
		Short: "Name the tickets a forge will report as conflicting for this branch",
		Long: "Lists the tickets that this branch and the default branch have both changed since they parted.\n\n" +
			"pin merges a ticket by its parts, but only in a clone where `pin hooks install` set the merge\n" +
			"driver up. A forge (GitHub, GitLab) merges tickets as plain text, and every change to a ticket\n" +
			"moves updated_at, so a pull request whose branch touched a ticket that has since changed on the\n" +
			"default branch is reported as conflicting. The way through is to merge the default branch into\n" +
			"yours locally, where the driver runs, and push the result.\n\n" +
			"The comparison is with origin's default branch as of your last fetch: run `git fetch` first for\n" +
			"a current answer. Exits 1 when there is something to settle. With the hooks installed, a push\n" +
			"prints the same list as a warning and goes ahead.",
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			cwd, err := os.Getwd()
			if err != nil {
				failf("Error: %v\n", err)
				return
			}
			top, err := gitTopLevel(cwd)
			if err != nil {
				if hook {
					return
				}
				failf("Error: %v\n", err)
				return
			}
			reply, err := bothSidesChanged(top)
			if err != nil {
				if hook {
					return // a warning that cannot be worked out is not worth stopping a push
				}
				failf("Error: %v\n", err)
				return
			}
			if hook {
				if len(reply.Tickets) > 0 {
					fmt.Fprint(os.Stderr, "pin: "+mergeableAdvice(reply)+"The push goes ahead.\n")
				}
				return
			}
			if jsonOut {
				out, _ := json.MarshalIndent(reply, "", "  ")
				fmt.Println(string(out))
			} else if len(reply.Tickets) == 0 {
				switch {
				case reply.Why != "":
					fmt.Printf("Nothing to settle: %s.\n", reply.Why)
				default:
					fmt.Printf("Nothing to settle: no ticket has changed on both this branch and %s (as of your last fetch).\n", reply.Against)
				}
			} else {
				fmt.Print(mergeableAdvice(reply))
			}
			if len(reply.Tickets) > 0 {
				exitCode = 1
			}
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "emit the answer as JSON")
	cmd.Flags().BoolVar(&hook, "hook", false, "run as the pre-push hook: warn on stderr, never fail")
	_ = cmd.Flags().MarkHidden("hook")
	return cmd
}
