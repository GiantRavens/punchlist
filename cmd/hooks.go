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
	hookMarker    = "# pin-hook: managed by `pin hooks install`; edit pre-commit.local instead"
	hookName      = "pre-commit"
	hookLocalName = "pre-commit.local"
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
			if info, err := os.Stat(filepath.Join(top, filepath.FromSlash(scope), ".punchlist")); err != nil || !info.IsDir() {
				continue
			}
			findings = append(findings, stagedFinding{Path: path, Reason: g.reason})
			break
		}
	}
	sort.Slice(findings, func(i, j int) bool { return findings[i].Path < findings[j].Path })
	return findings, nil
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
	if len(findings) == 0 {
		// said only when someone is watching: as a hook this runs on every commit
		if os.Getenv("PIN_HOOK") == "" {
			fmt.Println("staged: no private tickets or machine-local pin state in the index")
		}
		return nil
	}
	fmt.Fprintf(os.Stderr, "pin: %d path(s) in the index must not be committed:\n", len(findings))
	for _, f := range findings {
		fmt.Fprintf(os.Stderr, "  %s  (%s)\n", f.Path, f.Reason)
	}
	fmt.Fprintln(os.Stderr, "Take each out of the index, keeping the file on disk:")
	for _, f := range findings {
		fmt.Fprintf(os.Stderr, "  git rm --cached -- %q\n", f.Path)
	}
	fmt.Fprintln(os.Stderr, "To share a ticket on purpose, move it first: pin share ID")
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
			if hookIsOurs(filepath.Join(dir, hookName)) {
				fmt.Printf("Commit guard installed: %s\n", filepath.Join(dir, hookName))
				if _, err := os.Stat(filepath.Join(dir, hookLocalName)); err == nil {
					fmt.Printf("Chains your own hook: %s\n", filepath.Join(dir, hookLocalName))
				}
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
	return err == nil && strings.Contains(string(raw), hookMarker)
}

// hookScript is the pre-commit hook. It runs the user's own hook first, then
// the guard. If pin cannot be found it refuses the commit and says why: a
// privacy guard that silently stops guarding is worse than none.
func hookScript(pinPath string) string {
	return "#!/bin/sh\n" +
		hookMarker + "\n" +
		"hook_dir=$(dirname \"$0\")\n" +
		"if [ -x \"$hook_dir/" + hookLocalName + "\" ]; then\n" +
		"  \"$hook_dir/" + hookLocalName + "\" \"$@\" || exit $?\n" +
		"fi\n" +
		"PIN=" + shellQuote(pinPath) + "\n" +
		"if [ ! -x \"$PIN\" ]; then PIN=$(command -v pin 2>/dev/null); fi\n" +
		"if [ -z \"$PIN\" ]; then\n" +
		"  echo \"pin: the commit guard cannot find pin, so it cannot check for private tickets.\" >&2\n" +
		"  echo \"     Install pin, or remove the guard with: rm \\\"$0\\\"\" >&2\n" +
		"  exit 1\n" +
		"fi\n" +
		"PIN_HOOK=1 exec \"$PIN\" doctor --staged\n"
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
	hook := filepath.Join(dir, hookName)
	local := filepath.Join(dir, hookLocalName)

	if _, err := os.Stat(hook); err == nil && !hookIsOurs(hook) {
		if _, err := os.Stat(local); err == nil {
			return fmt.Errorf("%s and %s both exist and neither is pin's; add `pin doctor --staged` to your own hook by hand", hook, local)
		}
		if err := os.Rename(hook, local); err != nil {
			return err
		}
		fmt.Printf("Kept your existing hook as %s; it runs first.\n", local)
	}
	if err := os.WriteFile(hook, []byte(hookScript(pinPath)), 0755); err != nil {
		return err
	}
	fmt.Printf("Installed commit guard: %s\n", hook)
	fmt.Println("It refuses a commit that holds a private ticket. It guards against accidents: --no-verify skips it.")
	return nil
}

func uninstallHook() error {
	dir, err := hooksDir()
	if err != nil {
		return err
	}
	hook := filepath.Join(dir, hookName)
	local := filepath.Join(dir, hookLocalName)
	if !hookIsOurs(hook) {
		fmt.Println("The commit guard is not installed here.")
		return nil
	}
	if err := os.Remove(hook); err != nil {
		return err
	}
	if _, err := os.Stat(local); err == nil {
		if err := os.Rename(local, hook); err != nil {
			return err
		}
		fmt.Printf("Removed the commit guard and restored your hook: %s\n", hook)
		return nil
	}
	fmt.Println("Removed the commit guard.")
	return nil
}
