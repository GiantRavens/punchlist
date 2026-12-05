package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// cloneSet is the two-clone harness for shared-scope tests (pin #55): one bare
// "remote" and N independent clones, all inside t.TempDir(). pin runs
// in-process against a clone (chdir, like every other cmd test); git runs as a
// subprocess with the user's global and system config masked, so nothing is
// read from or written to the developer's machine and no network is touched.
//
// Fixtures are synthetic. Never seed a cloneSet from a real task store.
type cloneSet struct {
	t      *testing.T
	base   string
	remote string
	clones map[string]string
}

// newCloneSet builds the remote, seeds it with an initialised pin scope on
// branch main, and clones it once per name. Skips when git is not installed.
func newCloneSet(t *testing.T, names ...string) *cloneSet {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	base := t.TempDir()
	// macOS hands out /var/... which resolves to /private/var/...; pin and git
	// must agree on one spelling
	if resolved, err := filepath.EvalSymlinks(base); err == nil {
		base = resolved
	}
	cs := &cloneSet{t: t, base: base, remote: filepath.Join(base, "remote.git"), clones: map[string]string{}}
	if err := os.MkdirAll(filepath.Join(base, "home"), 0755); err != nil {
		t.Fatal(err)
	}
	// pin itself shells out to git (ignore rules, the index), in-process, so
	// the same masking must hold for the test process, not only our own calls
	for _, kv := range cs.gitEnv()[len(os.Environ()):] {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}

	cs.gitIn(base, "init", "--bare", "--initial-branch=main", cs.remote)

	seed := filepath.Join(base, "seed")
	cs.gitIn(base, "clone", cs.remote, seed)
	cs.clones["seed"] = seed
	cs.pin("seed", "init")
	cs.commitAll("seed", "init pin scope")
	cs.git("seed", "push", "origin", "HEAD:main")
	delete(cs.clones, "seed")

	for _, name := range names {
		dir := filepath.Join(base, name)
		cs.gitIn(base, "clone", cs.remote, dir)
		cs.clones[name] = dir
	}
	return cs
}

func (cs *cloneSet) dir(name string) string {
	cs.t.Helper()
	dir, ok := cs.clones[name]
	if !ok {
		cs.t.Fatalf("no clone named %q", name)
	}
	return dir
}

// gitEnv masks every config source outside the temp dir.
func (cs *cloneSet) gitEnv() []string {
	return append(os.Environ(),
		"HOME="+filepath.Join(cs.base, "home"),
		"XDG_CONFIG_HOME="+filepath.Join(cs.base, "home"),
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Test Author", "GIT_AUTHOR_EMAIL=author@example.invalid",
		"GIT_COMMITTER_NAME=Test Author", "GIT_COMMITTER_EMAIL=author@example.invalid",
		"GIT_MERGE_AUTOEDIT=no",
	)
}

func (cs *cloneSet) gitInTry(dir string, args ...string) (string, error) {
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = cs.gitEnv()
	out, err := c.CombinedOutput()
	return string(out), err
}

func (cs *cloneSet) gitIn(dir string, args ...string) string {
	cs.t.Helper()
	out, err := cs.gitInTry(dir, args...)
	if err != nil {
		cs.t.Fatalf("git %s (in %s): %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return out
}

// git runs git in a clone and fails the test on a non-zero exit.
func (cs *cloneSet) git(name string, args ...string) string {
	cs.t.Helper()
	return cs.gitIn(cs.dir(name), args...)
}

// gitTry runs git in a clone and hands back the error, for steps that are
// expected to fail (a rejected push, a conflicted merge, a refused commit).
func (cs *cloneSet) gitTry(name string, args ...string) (string, error) {
	cs.t.Helper()
	return cs.gitInTry(cs.dir(name), args...)
}

// pinTry runs pin in-process inside a clone. ok is false when the command
// returned an error or reported one through failf.
func (cs *cloneSet) pinTry(name string, args ...string) (out string, ok bool) {
	cs.t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		cs.t.Fatal(err)
	}
	if err := os.Chdir(cs.dir(name)); err != nil {
		cs.t.Fatal(err)
	}
	defer os.Chdir(wd)

	exitCode = 0
	out, err = executeCommand(args...)
	ok = err == nil && exitCode == 0
	exitCode = 0
	return out, ok
}

// pin runs pin in a clone and fails the test if the command failed.
func (cs *cloneSet) pin(name string, args ...string) string {
	cs.t.Helper()
	out, ok := cs.pinTry(name, args...)
	if !ok {
		cs.t.Fatalf("pin %s (in %s) failed\n%s", strings.Join(args, " "), name, out)
	}
	return out
}

// commitAll stages everything git would normally pick up and commits it.
func (cs *cloneSet) commitAll(name, msg string) {
	cs.t.Helper()
	cs.git(name, "add", "-A")
	cs.git(name, "commit", "-m", msg)
}

// push sends the clone's branch to the remote's main.
func (cs *cloneSet) push(name string) {
	cs.t.Helper()
	cs.git(name, "push", "origin", "HEAD:main")
}

// pullMerge fetches main and merges it (never rebases), returning git's
// output and error so a test can assert on a conflict.
func (cs *cloneSet) pullMerge(name string) (string, error) {
	cs.t.Helper()
	return cs.gitTry(name, "pull", "--no-rebase", "--no-edit", "origin", "main")
}

// taskFiles lists the task files in a clone, relative to its tasks/ folder,
// subfolders included.
func (cs *cloneSet) taskFiles(name string) []string {
	cs.t.Helper()
	root := filepath.Join(cs.dir(name), "tasks")
	var files []string
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".md") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		files = append(files, rel)
		return nil
	})
	sort.Strings(files)
	return files
}

// read returns a file's content from a clone, relative to the clone root.
func (cs *cloneSet) read(name, rel string) string {
	cs.t.Helper()
	b, err := os.ReadFile(filepath.Join(cs.dir(name), rel))
	if err != nil {
		cs.t.Fatal(err)
	}
	return string(b)
}

// assertNothingEscaped fails if the harness left anything in the masked HOME,
// the one place a stray git or pin write outside the clones would land.
func (cs *cloneSet) assertNothingEscaped() {
	cs.t.Helper()
	entries, err := os.ReadDir(filepath.Join(cs.base, "home"))
	if err != nil {
		cs.t.Fatal(err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		cs.t.Fatalf("something wrote to the masked HOME: %v", names)
	}
}
