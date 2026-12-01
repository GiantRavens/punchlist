package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
)

// The commit guard (pin #57). Git ignore keeps private tickets out of a
// commit day to day; this catches what ignore cannot: `git add -f`, and a
// file that was tracked before it was made private. It reads the index, the
// content git is about to commit, never the working tree.
//
// A hook can be skipped (--no-verify), so this guards against accidents, not
// intent. CI should run the same check for contributors without the hook.

const (
	hookMarker = "# pin-hook: managed by `pin hooks install`; put your own in <this name>.local instead"
)

// stagedFinding is one path in the index that must not be committed.
type stagedFinding struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// guardedSegments are the path shapes that never belong in a commit, each
// with the directory, relative to the match, that must hold a .punchlist for
// the match to count as pin's (so an unrelated tasks/private/ in some other
// project is left alone).
var guardedSegments = []struct {
	segment string
	reason  string
}{
	{"tasks/" + privateDirName + "/", "private ticket"},
	{".punchlist/" + localDirName + "/", "machine-local pin state"},
	{".trash/", "deleted ticket (pin trash)"},
}

// stagedPrivatePaths lists index entries under a pin scope's private, local
// or trash folders. top is the work tree root.
func stagedPrivatePaths(top string) ([]stagedFinding, error) {
	out, err := git(top, "ls-files", "--cached", "-z")
	if err != nil {
		return nil, err
	}
	var findings []stagedFinding
	for _, path := range strings.Split(out, "\x00") {
		if path == "" {
			continue
		}
		for _, g := range guardedSegments {
			scope, ok := scopePrefix(path, g.segment)
			if !ok {
				continue
			}
			if !isPinScopeDir(top, scope) {
				continue
			}
			reason := g.reason
			if strings.HasSuffix(strings.ToLower(path), ".notes") {
				reason = "private notes on a ticket"
			}
			findings = append(findings, stagedFinding{Path: path, Reason: reason})
			break
		}
	}
	sort.Slice(findings, func(i, j int) bool { return findings[i].Path < findings[j].Path })
	return findings, nil
}

// isPinScopeDir reports whether scope (a path inside the work tree, "" for
// its root) holds a .punchlist folder.
func isPinScopeDir(top, scope string) bool {
	info, err := os.Stat(filepath.Join(top, filepath.FromSlash(scope), ".punchlist"))
	return err == nil && info.IsDir()
}

// scopePrefix finds segment in path at a directory boundary and returns the
// path before it: "a/b/tasks/private/x.md" with "tasks/private/" gives "a/b".
//
// The match ignores case. On a case-insensitive disk (macOS, Windows)
// `git add -f tasks/Private/x.md` reaches the private file and records that
// spelling in the index, so an exact match would wave it through.
func scopePrefix(path, segment string) (string, bool) {
	lowPath, lowSeg := strings.ToLower(path), strings.ToLower(segment)
	if strings.HasPrefix(lowPath, lowSeg) {
		return "", true
	}
	if i := strings.Index(lowPath, "/"+lowSeg); i >= 0 {
		return path[:i], true
	}
	return "", false
}

// runStagedGuard is `pin doctor --staged`. It needs a git work tree but not
// a pin scope at the current directory, because a hook runs at the repo root
// and scopes may sit anywhere below it.
func runStagedGuard() error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	top, err := gitTopLevel(cwd)
	if err != nil {
		return err
	}
	findings, err := stagedPrivatePaths(top)
	if err != nil {
		return err
	}
	secrets, audited, err := stagedSecrets(top)
	if err != nil {
		return err
	}
	if len(findings) == 0 && len(secrets) == 0 {
		// said only when someone is watching: as a hook this runs on every commit
		if os.Getenv("PIN_HOOK") == "" {
			fmt.Println("staged: no private tickets or machine-local pin state in the index")
			if audited {
				fmt.Println("staged: nothing is pending, so every tracked ticket was scanned: no credentials found")
			} else {
				fmt.Println("staged: no credentials found in the tickets this commit changes")
			}
		}
		return nil
	}
	if len(findings) > 0 {
		fmt.Fprintf(os.Stderr, "pin: %d path(s) in the index must not be committed:\n", len(findings))
		for _, f := range findings {
			fmt.Fprintf(os.Stderr, "  %s  (%s)\n", f.Path, f.Reason)
		}
		fmt.Fprintln(os.Stderr, "Take each out of the index, keeping the file on disk:")
		for _, f := range findings {
			fmt.Fprintf(os.Stderr, "  git rm --cached -- %q\n", f.Path)
		}
		fmt.Fprintln(os.Stderr, "To share a ticket on purpose, move it first: pin share ID")
	}
	if len(secrets) > 0 {
		// the matched text is never printed: line and kind only
		fmt.Fprintf(os.Stderr, "pin: %d ticket(s) in the index hold what looks like a credential:\n", len(secrets))
		for _, s := range secrets {
			for _, g := range groupHits(s.Hits) {
				fmt.Fprintf(os.Stderr, "  %s: %s  %s\n", s.shownPath(), g.where(), g.Label)
			}
			if s.InTitle {
				fmt.Fprintln(os.Stderr, "    (it is in the title, so the file name holds it too: the ticket needs a new title and file name)")
			}
		}
		// git writes MERGE_HEAD only after pre-merge-commit has passed, so the
		// hook says which one it is; a conflict resolved by hand has the file
		_, mergeErr := git(top, "rev-parse", "-q", "--verify", "MERGE_HEAD")
		if os.Getenv("PIN_HOOK") == "pre-merge-commit" || mergeErr == nil {
			// the merging user may not have written it, and cannot recall it
			fmt.Fprintln(os.Stderr, "This is a merge. If the ticket came from the other branch, the text is already in that branch's")
			fmt.Fprintln(os.Stderr, "history: taking it out here does not recall it. Treat the credential as exposed and have it rotated.")
			fmt.Fprintln(os.Stderr, "`git merge --abort` backs the merge out. To finish it anyway: git commit --no-verify")
		}
		fmt.Fprintln(os.Stderr, "A credential does not belong in a ticket. Take it out, say where it lives instead, and stage the ticket again.")
		fmt.Fprintln(os.Stderr, "If it was ever pushed, rotate it: history keeps what was committed.")
		fmt.Fprintln(os.Stderr, "If a line is not a credential, record that on the ticket and stage it again:")
		for _, s := range secrets {
			ref := s.Ref
			if ref == "" {
				ref = "ID"
			}
			fmt.Fprintf(os.Stderr, "  pin share %s --allow-flagged    # %s\n", ref, s.shownPath())
		}
	}
	exitCode = 1
	return nil
}

func newHooksCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "hooks",
		Short: "Show whether the commit guard is installed in this repo",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			dir, err := hooksDir()
			if err != nil {
				failf("Error: %v\n", err)
				return
			}
			installed := 0
			for _, name := range guardHooks {
				if !hookIsOurs(filepath.Join(dir, name)) {
					continue
				}
				installed++
				fmt.Printf("Hook installed: %s\n", filepath.Join(dir, name))
				if _, err := os.Stat(filepath.Join(dir, name+".local")); err == nil {
					fmt.Printf("Chains your own hook: %s\n", filepath.Join(dir, name+".local"))
				}
			}
			if installed == len(guardHooks) {
				if mergeDriverInstalled() {
					fmt.Println("Merge driver installed: tickets are merged by structure.")
				} else {
					fmt.Println("Merge driver not installed (tickets merge as plain text; `pin resolve` repairs a conflict). Run `pin hooks install` again.")
				}
				return
			}
			if installed > 0 {
				// an install by a pin that knew fewer hooks
				fmt.Println("The hooks are only partly installed (an earlier pin wrote fewer of them). Run `pin hooks install` again.")
				exitCode = 1
				return
			}
			fmt.Println("Commit guard not installed. Run `pin hooks install`.")
		},
	}
	var pinPath string
	install := &cobra.Command{
		Use:   "install",
		Short: "Install a pre-commit hook that refuses to commit private tickets",
		Long: "Writes a pre-commit hook that runs `pin doctor --staged`. An existing pre-commit hook is kept:\n" +
			"it is renamed to pre-commit.local and run first. The hook lives in this clone only; git never\n" +
			"installs hooks from a repository, so each contributor runs this once. Nothing else in git is changed.",
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			if err := installHook(pinPath); err != nil {
				failf("Error: %v\n", err)
			}
		},
	}
	install.Flags().StringVar(&pinPath, "pin", "", "pin binary the hook should call (default: this one)")
	uninstall := &cobra.Command{
		Use:   "uninstall",
		Short: "Remove the commit guard and put back any hook it chained",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			if err := uninstallHook(); err != nil {
				failf("Error: %v\n", err)
			}
		},
	}
	cmd.AddCommand(install, uninstall)
	return cmd
}

// hooksDir is where git looks for hooks in this clone (core.hooksPath and
// worktrees included), as an absolute path.
func hooksDir() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if _, err := gitTopLevel(cwd); err != nil {
		return "", err
	}
	out, err := git(cwd, "rev-parse", "--git-path", "hooks")
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(out) {
		out = filepath.Join(cwd, out)
	}
	return filepath.Clean(out), nil
}

func hookIsOurs(path string) bool {
	raw, err := os.ReadFile(path)
	return err == nil && strings.Contains(string(raw), "# pin-hook: managed by `pin hooks install`")
}

// pinHook is one git hook pin installs.
type pinHook struct {
	name string
	args string // what pin is run with; "$1" is the hook's first argument
	// guard hooks stop the commit when pin cannot be found: a check that
	// silently stops checking is worse than none. The others run after the
	// fact and simply do nothing without pin.
	guard bool
}

// pinHooks are the hooks `pin hooks install` writes.
//
// pre-commit covers an ordinary commit; pre-merge-commit covers a merge that
// git completes on its own, which never runs pre-commit and would otherwise
// bring another branch's ticket in unchecked. (A fast-forward makes no commit
// and runs neither: what arrives that way was committed elsewhere, and CI is
// the check on it.) commit-msg rewrites a ticket number in a Pin: trailer to
// its key (pin #62). post-commit, post-merge and post-rewrite close the
// tickets that a commit landing on the default branch finishes. pre-push
// names the tickets that this branch and the default branch both changed,
// which a forge will report as a conflict; it never stops a push.
var pinHooks = []pinHook{
	{"pre-commit", "doctor --staged", true},
	{"pre-merge-commit", "doctor --staged", true},
	{"commit-msg", `trailers "$1"`, true},
	{"post-commit", "close-merged --hook", false},
	{"post-merge", "close-merged --hook", false},
	// a rebase (and `git pull --rebase`) runs neither of those two
	{"post-rewrite", `close-merged --hook --rewrite "$1"`, false},
	// a warning only: the tickets a forge will call conflicting (pin #71)
	{"pre-push", "mergeable --hook", false},
}

// guardHooks names every hook pin installs.
var guardHooks = func() []string {
	names := make([]string, 0, len(pinHooks))
	for _, h := range pinHooks {
		names = append(names, h.name)
	}
	return names
}()

// hookScript is one hook. It runs the user's own hook of that name first,
// then pin.
func hookScript(pinPath, name string) string {
	hook := pinHook{name: name, args: "doctor --staged", guard: true}
	for _, h := range pinHooks {
		if h.name == name {
			hook = h
		}
	}
	missing := "  exit 0\n"
	if hook.guard {
		missing = "  echo \"pin: the " + name + " hook cannot find pin, so it cannot check this commit.\" >&2\n" +
			"  echo \"     Install pin, or remove the hook with: rm \\\"$0\\\"\" >&2\n" +
			"  exit 1\n"
	}
	return "#!/bin/sh\n" +
		hookMarker + "\n" +
		"hook_dir=$(dirname \"$0\")\n" +
		"if [ -x \"$hook_dir/" + name + ".local\" ]; then\n" +
		"  \"$hook_dir/" + name + ".local\" \"$@\" || exit $?\n" +
		"fi\n" +
		"PIN=" + shellQuote(pinPath) + "\n" +
		"if [ ! -x \"$PIN\" ]; then PIN=$(command -v pin 2>/dev/null); fi\n" +
		"if [ -z \"$PIN\" ]; then\n" +
		missing +
		"fi\n" +
		hookTail(hook)
}

// hookTail is the line that runs pin. pre-push only warns, so nothing pin
// does there may stop the push: not an older pin that has no such command
// (the recorded binary gone, PATH's one found instead), not a crash. The
// post-* hooks may exec: git ignores how they exit.
func hookTail(hook pinHook) string {
	if hook.name == "pre-push" {
		// what pin says is shown only if pin succeeded: an older pin's error
		// about a command it does not have is noise in the middle of a push
		return "out=$(PIN_HOOK=" + hook.name + " \"$PIN\" " + hook.args + " 2>&1) && [ -n \"$out\" ] && printf '%s\\n' \"$out\" >&2\nexit 0\n"
	}
	return "PIN_HOOK=" + hook.name + " exec \"$PIN\" " + hook.args + "\n"
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func installHook(pinPath string) error {
	dir, err := hooksDir()
	if err != nil {
		return err
	}
	if pinPath == "" {
		exe, err := os.Executable()
		if err != nil {
			return fmt.Errorf("cannot locate this pin binary; pass --pin PATH: %w", err)
		}
		// not symlink-resolved: under Homebrew the resolved path is the
		// versioned Cellar directory, which the next upgrade deletes
		pinPath = exe
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	// check every hook before writing any, so a refusal changes nothing
	for _, name := range guardHooks {
		hook, local := filepath.Join(dir, name), filepath.Join(dir, name+".local")
		if _, err := os.Stat(hook); err == nil && !hookIsOurs(hook) {
			if _, err := os.Stat(local); err == nil {
				return fmt.Errorf("%s and %s both exist and neither is pin's; nothing was installed. Move one of them aside and run `pin hooks install` again", hook, local)
			}
		}
	}
	for _, name := range guardHooks {
		hook, local := filepath.Join(dir, name), filepath.Join(dir, name+".local")
		if _, err := os.Stat(hook); err == nil && !hookIsOurs(hook) {
			if err := os.Rename(hook, local); err != nil {
				return err
			}
			fmt.Printf("Kept your existing hook as %s; it runs first.\n", local)
		}
		if err := os.WriteFile(hook, []byte(hookScript(pinPath, name)), 0755); err != nil {
			return err
		}
		fmt.Printf("Installed hook: %s\n", hook)
	}
	fmt.Println("They refuse a commit or merge that holds a private ticket, or a ticket with a credential in it;")
	fmt.Println("rewrite a ticket number in a Pin: or Closes-Pin: trailer to its key; and close a ticket when a")
	fmt.Println("commit with Closes-Pin lands on the default branch. A push warns when this branch and the default")
	fmt.Println("branch both changed a ticket (`pin mergeable`). They guard against accidents: --no-verify skips them.")
	return installMergeDriver(pinPath)
}

func uninstallHook() error {
	dir, err := hooksDir()
	if err != nil {
		return err
	}
	removed := false
	for _, name := range guardHooks {
		hook, local := filepath.Join(dir, name), filepath.Join(dir, name+".local")
		if !hookIsOurs(hook) {
			continue
		}
		if err := os.Remove(hook); err != nil {
			return err
		}
		removed = true
		if _, err := os.Stat(local); err == nil {
			if err := os.Rename(local, hook); err != nil {
				return err
			}
			fmt.Printf("Removed the commit guard and restored your hook: %s\n", hook)
			continue
		}
		fmt.Printf("Removed the commit guard: %s\n", hook)
	}
	if !removed {
		fmt.Println("The commit guard is not installed here.")
	}
	uninstallMergeDriver()
	return nil
}
