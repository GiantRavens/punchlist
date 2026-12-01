package cmd

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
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
	// RemovedOn is "branch" or "default" when one side no longer has the
	// file (deleted, renamed, or made private) and the other changed it.
	// The merge driver cannot settle that: a person chooses.
	RemovedOn string `json:"removed_on,omitempty"`
}

type mergeableReply struct {
	Branch  string `json:"branch"`
	Default string `json:"default_branch"`
	// Against is the ref compared with: origin/<default> as of the last
	// fetch, or the local default branch where origin has none.
	Against string            `json:"against"`
	Tickets []mergeableTicket `json:"tickets"`
	// Why says, when Tickets is empty for a reason other than "none", what
	// the reason was.
	Why string `json:"why,omitempty"`
}

// ticketFolder gives the scope folder of a path that sits directly in a
// tasks/ folder ("" for the work tree's root), and whether it does.
func ticketFolder(rel string) (string, bool) {
	if !strings.HasSuffix(strings.ToLower(rel), ".md") {
		return "", false
	}
	dir := filepath.ToSlash(filepath.Dir(rel))
	if dir != "tasks" && !strings.HasSuffix(dir, "/tasks") {
		return "", false
	}
	return strings.TrimSuffix(strings.TrimSuffix(dir, "tasks"), "/"), true
}

// scopeAt reports a pin scope at folder, in the work tree or in either of
// the two commits compared: a scope removed on this branch is still one on
// the other side.
func scopeAt(top, folder string, revs ...string) bool {
	if isPinScopeDir(top, folder) {
		return true
	}
	path := ".punchlist"
	if folder != "" {
		path = folder + "/.punchlist"
	}
	for _, rev := range revs {
		if kind, err := git(top, "cat-file", "-t", rev+":"+path); err == nil && kind == "tree" {
			return true
		}
	}
	return false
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

// blobAt gives the object id and content of path in rev; ok is false when
// rev does not hold it.
func blobAt(top, rev, path string) (id, text string, ok bool) {
	id, err := git(top, "rev-parse", "-q", "--verify", rev+":"+path)
	if err != nil || id == "" {
		return "", "", false
	}
	text, err = git(top, "cat-file", "blob", id)
	if err != nil {
		return "", "", false
	}
	return id, text, true
}

// mergeTarget names the default branch and the ref to compare with.
func mergeTarget(top string) (def, against, why string) {
	def = defaultBranchName(top)
	if def == "" {
		// no origin/HEAD and no local main or master: a fetched one will do
		for _, name := range []string{"main", "master"} {
			if _, err := git(top, "rev-parse", "-q", "--verify", "refs/remotes/origin/"+name); err == nil {
				def = name
				break
			}
		}
	}
	if def == "" {
		return "", "", "pin cannot tell which branch is the default here. If origin has one: git remote set-head origin -a"
	}
	against = "origin/" + def
	if _, err := git(top, "rev-parse", "-q", "--verify", "refs/remotes/"+against); err != nil {
		against = def
		if _, err := git(top, "rev-parse", "-q", "--verify", "refs/heads/"+def); err != nil {
			return def, "", "there is no " + def + " branch here to compare with"
		}
	}
	return def, against, ""
}

// bothSidesChanged lists the tickets changed at tip and on the default
// branch since the two parted. tip is a commit; label names it for people.
func bothSidesChanged(top, tip, label string) (mergeableReply, error) {
	reply := mergeableReply{Branch: label, Tickets: []mergeableTicket{}}
	def, against, why := mergeTarget(top)
	reply.Default, reply.Against, reply.Why = def, against, why
	if why != "" {
		return reply, nil
	}
	if label == def && against == def {
		reply.Why = "this is the default branch"
		return reply, nil
	}
	base, err := git(top, "merge-base", tip, against)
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
	ours, err := changedPaths(top, base, tip)
	if err != nil {
		return reply, err
	}
	var paths []string
	for p := range ours {
		if theirs[p] {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	for _, p := range paths {
		folder, ok := ticketFolder(p)
		if !ok || !scopeAt(top, folder, tip, against) {
			continue
		}
		ourID, ourText, ourOK := blobAt(top, tip, p)
		theirID, theirText, theirOK := blobAt(top, against, p)
		if !ourOK && !theirOK {
			continue // gone on both sides: nothing to merge
		}
		if ourOK && theirOK && ourID == theirID {
			continue // the same change on both sides (a squash, a cherry-pick)
		}
		mt := mergeableTicket{Path: p}
		text := ourText
		switch {
		case !ourOK:
			mt.RemovedOn, text = "branch", theirText
		case !theirOK:
			mt.RemovedOn = "default"
		}
		t, err := task.ParseBytes([]byte(text), p)
		if err != nil || !isTicket(t) {
			continue // a README or loose notes under tasks/: git's to merge
		}
		mt.Key, mt.ID, mt.Title = t.Key, t.ID, t.Title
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
	fmt.Fprintf(&b, "%d %s changed both on %s and on %s since they parted:\n", n, what, sideName(reply), reply.Against)
	removed := 0
	for _, t := range reply.Tickets {
		name := t.Key
		if name == "" && t.ID > 0 {
			name = fmt.Sprintf("%d", t.ID)
		}
		if name == "" {
			name = stripControl(t.Path)
		}
		line := fmt.Sprintf("  %s  %s", name, redactSecrets(stripControl(t.Title)))
		switch t.RemovedOn {
		case "branch":
			line += "  (removed, renamed or made private on this branch; edited on " + reply.Against + ")"
			removed++
		case "default":
			line += "  (edited on this branch; removed or renamed on " + reply.Against + ")"
			removed++
		}
		b.WriteString(line + "\n")
	}
	b.WriteString("A forge (GitHub, GitLab) merges tickets as plain text and will report a pull request from this branch as conflicting.\n")
	if removed < n {
		if mergeDriverInstalled() {
			fmt.Fprintf(&b, "Settle it here, where pin's merge driver runs:  git merge %s   then push.\n", reply.Against)
		} else {
			fmt.Fprintf(&b, "Settle it here:  pin hooks install   then  git merge %s   then push.\n", reply.Against)
			b.WriteString("(Without the hooks: git merge, then `pin resolve`, `git add` the tickets, and commit.)\n")
		}
	}
	if removed > 0 {
		fmt.Fprintf(&b, "A ticket one side removed is not the merge driver's to settle: `git merge %s` will stop on it, and you choose which side stands.\n", reply.Against)
	}
	return b.String()
}

func sideName(reply mergeableReply) string {
	if reply.Branch == "" {
		return "this commit"
	}
	return "branch " + reply.Branch
}

// pushedBranches reads what git hands a pre-push hook on stdin, one line per
// ref: "<local ref> <local sha> <remote ref> <remote sha>". It keeps the
// branches being created or updated, by the commit pushed.
func pushedBranches(r io.Reader) (tips []string, names map[string]string) {
	names = map[string]string{}
	scan := bufio.NewScanner(r)
	scan.Buffer(make([]byte, 64*1024), 1024*1024)
	for scan.Scan() {
		f := strings.Fields(scan.Text())
		if len(f) != 4 || !strings.HasPrefix(f[2], "refs/heads/") {
			continue // a tag, or nothing we know
		}
		if strings.Trim(f[1], "0") == "" {
			continue // a branch being deleted
		}
		if _, seen := names[f[1]]; !seen {
			tips = append(tips, f[1])
		}
		names[f[1]] = strings.TrimPrefix(f[2], "refs/heads/")
	}
	return tips, names
}

// stdinIsPiped is false at a terminal, where reading would wait on a person.
func stdinIsPiped() bool {
	info, err := os.Stdin.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice == 0
}

// runMergeableHook is the pre-push hook. It warns and never fails: whatever
// goes wrong, the push is the person's to make.
func runMergeableHook(top string) {
	if !stdinIsPiped() {
		return
	}
	tips, names := pushedBranches(os.Stdin)
	for _, tip := range tips {
		def, _, why := mergeTarget(top)
		if why != "" || names[tip] == def {
			continue // a push of the default branch itself is git's to accept or refuse
		}
		reply, err := bothSidesChanged(top, tip, names[tip])
		if err != nil || len(reply.Tickets) == 0 {
			continue
		}
		fmt.Fprint(os.Stderr, "pin: "+mergeableAdvice(reply)+"The push goes ahead.\n")
	}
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
			"yours locally, where the driver runs, and push the result. A ticket that one side removed,\n" +
			"renamed or made private is listed too, and marked: that one is yours to settle by hand.\n\n" +
			"The comparison is with origin's default branch as of your last fetch: run `git fetch` first for\n" +
			"a current answer. Exits 1 when there is something to settle. With the hooks installed, a push\n" +
			"of a branch prints the same list as a warning and goes ahead.",
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			cwd, err := os.Getwd()
			if err != nil {
				if !hook {
					failf("Error: %v\n", err)
				}
				return
			}
			top, err := gitTopLevel(cwd)
			if err != nil {
				if !hook {
					failf("Error: %v\n", err)
				}
				return
			}
			if hook {
				runMergeableHook(top)
				return
			}
			branch, _ := git(top, "symbolic-ref", "-q", "--short", "HEAD")
			reply, err := bothSidesChanged(top, "HEAD", branch)
			if err != nil {
				failf("Error: %v\n", err)
				return
			}
			if jsonOut {
				out, _ := json.MarshalIndent(reply, "", "  ")
				fmt.Println(string(out))
			} else if len(reply.Tickets) == 0 {
				switch {
				case reply.Why != "":
					fmt.Printf("Nothing to report: %s.\n", strings.TrimSuffix(reply.Why, "."))
				case strings.HasPrefix(reply.Against, "origin/"):
					fmt.Printf("Nothing to settle: no ticket has changed on both this branch and %s (as of your last fetch).\n", reply.Against)
				default:
					fmt.Printf("Nothing to settle: no ticket has changed on both this branch and your local %s (origin has no %s here to compare with).\n", reply.Against, reply.Against)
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
