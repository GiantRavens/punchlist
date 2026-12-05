package cmd

import (
	"bytes"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

// git runs one git command in dir and returns its trimmed stdout. pin only
// ever reads from git, except where a person asks it to set a clone up:
// `pin hooks install` writes hook files and the merge driver's entry in the
// clone's own config. It never commits, stages or pushes.
func git(dir string, args ...string) (string, error) {
	c := exec.Command("git", args...)
	c.Dir = dir
	var stdout, stderr bytes.Buffer
	c.Stdout, c.Stderr = &stdout, &stderr
	if err := c.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = err.Error()
		}
		return strings.TrimSpace(stdout.String()), fmt.Errorf("git %s: %s", strings.Join(args, " "), detail)
	}
	return strings.TrimRight(stdout.String(), "\n"), nil
}

// gitTopLevel is the work tree that contains dir, or an error when dir is
// not inside one (or git is not installed).
func gitTopLevel(dir string) (string, error) {
	out, err := git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("not inside a git work tree: %w", err)
	}
	return filepath.Clean(out), nil
}

// gitIgnoreRule reports the ignore rule that covers path (relative to dir),
// as "source:line:pattern", or "" when git would track it.
func gitIgnoreRule(dir, path string) string {
	out, err := git(dir, "check-ignore", "-v", "--no-index", "--", path)
	if err != nil || out == "" {
		return ""
	}
	if i := strings.IndexByte(out, '\t'); i >= 0 {
		return out[:i]
	}
	return out
}

// gitTracked reports whether path (relative to dir) is in the index.
func gitTracked(dir, path string) bool {
	_, err := git(dir, "ls-files", "--error-unmatch", "--", path)
	return err == nil
}

// gitLastCommit is the short hash of the last commit that touched path, or
// "" when the path has never been committed.
func gitLastCommit(dir, path string) string {
	out, err := git(dir, "log", "-1", "--format=%h", "--", path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}
