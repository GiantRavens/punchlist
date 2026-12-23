package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

// The two ways into mergeTicket (pin #60).

const (
	mergeDriverName = "pin"
	// driverArgs is what marks a merge.pin.driver setting as ours.
	driverArgs = "merge-file %O %A %B %P"
	// attributesMarker heads the lines pin writes to the clone's
	// info/attributes, so uninstall takes out those and nothing else.
	attributesMarker = "# pin: merge tickets by their structure (pin hooks install)"
)

// attributesLines route every .md under a tasks/ folder to the driver. They
// go in the clone's own .git/info/attributes, beside the driver setting they
// depend on, not in a tracked .gitattributes: a tracked file written in one
// clone and committed in another blocks the next pull. The pattern is wide on
// purpose; the driver hands anything that is not a ticket back to git.
var attributesLines = []string{
	"tasks/**/*.md merge=" + mergeDriverName,
	"**/tasks/**/*.md merge=" + mergeDriverName,
}

// ticketScope finds the pin scope a repository path belongs to: the folder
// holding the tasks/ directory the path is under, relative to the work tree
// ("" for its root). A folder that merely has "tasks" in its name, or a
// tasks/ folder with no .punchlist beside it, is not one.
func ticketScope(top, path string) (scope string, ok bool) {
	parts := strings.Split(path, "/")
	for i, part := range parts[:len(parts)-1] {
		if !strings.EqualFold(part, "tasks") {
			continue
		}
		scope = strings.Join(parts[:i], "/")
		if isPinScopeDir(top, scope) {
			return scope, true
		}
	}
	return "", false
}

// writeFileAtomic replaces a file in one step, so an interruption leaves the
// old content or the new, never part of each.
func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".pin-merge.tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// newMergeFileCmd is the git merge driver: `pin merge-file %O %A %B %P`. Git
// hands it the ancestor, our version and theirs as temp files and reads the
// result from ours. Exit 0 means merged; exit 1 means the file still holds
// conflict markers, which git then reports as a conflict in the usual way.
func newMergeFileCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "merge-file BASE OURS THEIRS [PATH]",
		Short:  "Merge three versions of a ticket by its structure (the git merge driver)",
		Hidden: true,
		Args:   cobra.RangeArgs(3, 4),
		Run: func(cmd *cobra.Command, args []string) {
			name := args[1]
			if len(args) == 4 {
				name = args[3]
			}
			read := func(p string) []byte {
				raw, _ := os.ReadFile(p)
				return raw
			}
			var res *mergeResult
			var err error
			// git runs a driver at the top of the work tree and gives the
			// path from there. A tasks/ folder that is not a pin scope's is
			// somebody else's markdown, whatever its front matter says.
			if cwd, cwdErr := os.Getwd(); cwdErr == nil && len(args) == 4 {
				if _, inScope := ticketScope(cwd, filepath.ToSlash(args[3])); !inScope {
					err = fmt.Errorf("it is not under a pin scope's tasks/ folder")
				}
			}
			if err == nil {
				res, err = mergeTicket(read(args[0]), read(args[1]), read(args[2]))
			}
			if err != nil {
				// not something to merge by structure: let git's own merge
				// have it, so the outcome is what it would be with no driver
				if os.Getenv("PIN_MERGE_VERBOSE") != "" {
					fmt.Fprintf(os.Stderr, "pin: %s is merged as plain text (%v)\n", name, err)
				}
				c := exec.Command("git", "merge-file", "-L", "ours", "-L", "base", "-L", "theirs", args[1], args[0], args[2])
				c.Stderr = os.Stderr
				if runErr := c.Run(); runErr != nil {
					exitCode = 1
				}
				return
			}
			if err := writeFileAtomic(args[1], res.Text); err != nil {
				failf("pin: cannot write the merged %s: %v\n", name, err)
				return
			}
			reportMerge(os.Stderr, name, res)
			if len(res.Conflicts) > 0 {
				exitCode = 1
			}
		},
	}
}

// reportMerge says what a merge settled by rule and what it left open.
func reportMerge(w *os.File, name string, res *mergeResult) {
	for _, o := range res.Overruled {
		fmt.Fprintf(w, "pin: %s: %s (recorded in its log)\n", name, o)
	}
	if len(res.Conflicts) > 0 {
		fmt.Fprintf(w, "pin: %s: both sides rewrote %s; the conflict markers are in that part only\n", name, strings.Join(res.Conflicts, ", "))
	}
}

// unmergedPaths lists the paths git holds in a conflicted state.
func unmergedPaths(top string) ([]string, error) {
	out, err := git(top, "diff", "--name-only", "--diff-filter=U", "-z")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, p := range strings.Split(out, "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// indexStage reads one of the three versions git keeps for an unmerged path:
// 1 the common ancestor, 2 ours, 3 theirs. ok is false when that stage does
// not exist (no ancestor for a file added on both sides; one side deleted it).
func indexStage(top, path string, stage int) (text []byte, ok bool) {
	c := exec.Command("git", "show", fmt.Sprintf(":%d:%s", stage, path))
	c.Dir = top
	out, err := c.Output()
	if err != nil {
		return nil, false
	}
	return out, true
}

func newResolveCmd() *cobra.Command {
	var confirm, force, syncCopies bool
	cmd := &cobra.Command{
		Use:   "resolve [path...]",
		Short: "Merge conflicted tickets by their structure, from the three versions git kept",
		Long: "After a merge or rebase stops on a ticket, `pin resolve` rebuilds it from the three versions in git's\n" +
			"index (the common ancestor, ours, theirs) instead of from the conflict markers:\n\n" +
			"  log and notes     every entry from both sides, in time order\n" +
			"  acceptance items  matched by text; a tick from either side stands\n" +
			"  tags, deps, refs  merged as sets\n" +
			"  state, priority,  a change on one side stands; on both, the later one wins and the other\n" +
			"  due, title        is written into the log with who set it\n" +
			"  prose sections    merged line by line; markers stay only where both rewrote the same lines\n\n" +
			"With no path it takes every conflicted ticket in the repository. It writes the working file and\n" +
			"stops: read it, then `git add` it yourself. pin never stages or commits.\n\n" +
			"`pin hooks install` also sets this up as a git merge driver, so most ticket merges never stop.\n" +
			"A clone without the driver gets the same result from this command.\n\n" +
			"A file that is not a well-formed ticket is left to git's own merge. A working file that no longer\n" +
			"holds conflict markers is taken as already edited by hand and left alone, unless --force.\n\n" +
			"`pin resolve --sync [ID...]` repairs a Syncthing conflict copy instead: it merges the copy into the\n" +
			"live ticket the same way, keeping every log line and note from both, and moves the copy to\n" +
			".punchlist/local/conflicts/. No git is needed. Run it from one machine only.\n\n" +
			"`pin resolve --confirm ID` acknowledges a merge that overruled or kept a DONE state, which\n" +
			"`pin doctor` lists until someone has looked.",
		Run: func(cmd *cobra.Command, args []string) {
			if confirm {
				runConfirmClash(args)
				return
			}
			if syncCopies {
				runResolveSync(args)
				return
			}
			cwd, err := os.Getwd()
			if err != nil {
				failf("Error: %v\n", err)
				return
			}
			top, err := gitTopLevel(cwd)
			if err != nil {
				failf("Error: %v\n", err)
				return
			}
			unmerged, err := unmergedPaths(top)
			if err != nil {
				failf("Error: %v\n", err)
				return
			}
			want := map[string]bool{}
			for _, a := range args {
				abs := a
				if !filepath.IsAbs(abs) {
					abs = filepath.Join(cwd, a)
				}
				if resolved, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
					abs = filepath.Join(resolved, filepath.Base(abs))
				}
				rel, err := filepath.Rel(top, abs)
				if err != nil {
					failf("Error: %s is not in this repository\n", a)
					return
				}
				want[filepath.ToSlash(rel)] = true
			}
			var tickets []string
			for _, p := range unmerged {
				if len(want) > 0 && !want[p] {
					continue
				}
				if _, ok := ticketScope(top, p); ok && strings.HasSuffix(p, ".md") {
					tickets = append(tickets, p)
				}
			}
			if len(tickets) == 0 {
				if len(want) > 0 {
					failf("None of those paths is a conflicted ticket. `git status` lists what is unmerged.\n")
					return
				}
				fmt.Println("No conflicted tickets.")
				return
			}
			open := 0
			for _, p := range tickets {
				ours, okOurs := indexStage(top, p, 2)
				theirs, okTheirs := indexStage(top, p, 3)
				if !okOurs || !okTheirs {
					fmt.Printf("%s: one side deleted this ticket and the other changed it; that is a decision, not a merge. Keep it with `git add`, or drop it with `git rm`.\n", p)
					open++
					continue
				}
				// the working file as git left it holds conflict markers. One
				// without them has been edited by hand since, and rebuilding
				// it from the index would throw that work away
				if working, readErr := os.ReadFile(filepath.Join(top, filepath.FromSlash(p))); readErr == nil && !force && !hasConflictMarkers(string(working)) {
					fmt.Printf("%s: the working file holds no conflict markers, so it looks already edited by hand. If it is right: git add -- %q. To rebuild it from the three versions anyway: pin resolve --force\n", p, p)
					open++
					continue
				}
				base, _ := indexStage(top, p, 1)
				res, err := mergeTicket(base, ours, theirs)
				if err != nil {
					fmt.Printf("%s: cannot be merged by structure (%v); resolve it by hand\n", p, err)
					open++
					continue
				}
				scope, _ := ticketScope(top, p)
				writeErr := withProjectWriteLock(filepath.Clean(filepath.Join(top, filepath.FromSlash(scope))), func() error {
					return writeFileAtomic(filepath.Join(top, filepath.FromSlash(p)), res.Text)
				})
				if writeErr != nil {
					failf("Error: %s: %v\n", p, writeErr)
					return
				}
				reportMerge(os.Stdout, p, res)
				if len(res.Conflicts) > 0 {
					open++
					fmt.Printf("%s: merged, apart from the part named above. Edit it, then: git add -- %q\n", p, p)
				} else {
					fmt.Printf("%s: merged. Read it, then: git add -- %q\n", p, p)
				}
			}
			if open > 0 {
				exitCode = 1
			}
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "rebuild a conflicted ticket even if its working file was already edited by hand")
	cmd.Flags().BoolVar(&syncCopies, "sync", false, "merge Syncthing conflict copies back into their tickets: pin resolve --sync [ID...]")
	cmd.Flags().BoolVar(&confirm, "confirm", false, "acknowledge a merge that settled a DONE state: pin resolve --confirm ID")
	return cmd
}

// runConfirmClash writes the acknowledgement doctor looks for.
func runConfirmClash(args []string) {
	if len(args) == 0 {
		failf("Give the task: pin resolve --confirm ID\n")
		return
	}
	ids, err := parseTaskIDs(args)
	if err != nil {
		failf("Invalid task IDs: %v\n", err)
		return
	}
	root, err := punchlistRoot()
	if err != nil {
		if printNotPunchlistError(err) {
			return
		}
		failf("Error locating scope: %v\n", err)
		return
	}
	err = withProjectWriteLock(root, func() error {
		for _, id := range ids {
			path, err := findTaskFile(id)
			if err != nil {
				return err
			}
			t, err := loadTask(path)
			if err != nil {
				return err
			}
			doneClash, claimClash := openClashes(t.Body)
			if doneClash == "" && claimClash == "" {
				fmt.Printf("Task %d has nothing a merge settled waiting to be confirmed.\n", id)
				continue
			}
			var parts []string
			if doneClash != "" {
				parts = append(parts, fmt.Sprintf("state stays %s (%s)", t.State, doneClash))
			}
			if claimClash != "" {
				who := t.Assignee
				if who == "" {
					who = "nobody"
				}
				parts = append(parts, fmt.Sprintf("assignee stays %s (%s)", who, claimClash))
			}
			addLog(t, mergeConfirmNote+": "+strings.Join(parts, "; "))
			if err := t.Write(path); err != nil {
				return err
			}
			fmt.Printf("Task %d: confirmed, %s.\n", id, strings.Join(parts, "; "))
		}
		return nil
	})
	if err != nil {
		failf("Error: %v\n", err)
	}
}

// attributesPath is the clone's own attributes file (never tracked).
func attributesPath(cwd string) (string, error) {
	out, err := git(cwd, "rev-parse", "--git-path", "info/attributes")
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(out) {
		out = filepath.Join(cwd, out)
	}
	return filepath.Clean(out), nil
}

// installMergeDriver points git at `pin merge-file` for this clone and routes
// ticket files to it. Both settings are the clone's own; nothing tracked is
// written. A merge.pin.driver that is not pin's is left alone.
func installMergeDriver(pinPath string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	if existing, err := git(cwd, "config", "--get", "merge."+mergeDriverName+".driver"); err == nil && existing != "" && !strings.Contains(existing, driverArgs) {
		fmt.Printf("This clone already has a merge driver named %q that is not pin's (%s); it is left as it is.\n", mergeDriverName, existing)
		fmt.Println("Tickets merge as plain text here. `pin resolve` repairs a conflicted ticket by structure.")
		return nil
	}
	if _, err := git(cwd, "config", "merge."+mergeDriverName+".name", "pin: merge a ticket by its structure"); err != nil {
		return err
	}
	if _, err := git(cwd, "config", "merge."+mergeDriverName+".driver", shellQuote(pinPath)+" "+driverArgs); err != nil {
		return err
	}
	path, err := attributesPath(cwd)
	if err != nil {
		return err
	}
	raw, _ := os.ReadFile(path)
	have := map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		have[strings.TrimSpace(line)] = true
	}
	var missing []string
	if !have[attributesMarker] {
		missing = append(missing, attributesMarker)
	}
	for _, line := range attributesLines {
		if !have[line] {
			missing = append(missing, line)
		}
	}
	if len(missing) > 0 {
		text := string(raw)
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += strings.Join(missing, "\n") + "\n"
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(text), 0644); err != nil {
			return err
		}
	}
	fmt.Println("Installed merge driver: tickets are merged by structure (log and notes unioned, fields by rule).")
	fmt.Printf("It is set up for this clone only (%s); nothing tracked was written.\n", path)
	return nil
}

// uninstallMergeDriver removes what installMergeDriver wrote, and only that.
func uninstallMergeDriver() {
	cwd, err := os.Getwd()
	if err != nil {
		return
	}
	if path, err := attributesPath(cwd); err == nil {
		if raw, readErr := os.ReadFile(path); readErr == nil && strings.Contains(string(raw), attributesMarker) {
			ours := map[string]bool{attributesMarker: true}
			for _, l := range attributesLines {
				ours[l] = true
			}
			var kept []string
			for _, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
				if !ours[line] {
					kept = append(kept, line)
				}
			}
			text := strings.Join(kept, "\n")
			if text != "" {
				text += "\n"
			}
			_ = os.WriteFile(path, []byte(text), 0644)
		}
	}
	if !mergeDriverInstalled() {
		return
	}
	_, _ = git(cwd, "config", "--unset", "merge."+mergeDriverName+".driver")
	_, _ = git(cwd, "config", "--unset", "merge."+mergeDriverName+".name")
	fmt.Println("Removed the merge driver. `pin resolve` still merges a conflicted ticket by structure.")
}

// mergeDriverInstalled reports whether this clone has pin's driver configured.
func mergeDriverInstalled() bool {
	cwd, err := os.Getwd()
	if err != nil {
		return false
	}
	out, err := git(cwd, "config", "--get", "merge."+mergeDriverName+".driver")
	return err == nil && strings.Contains(out, driverArgs)
}
