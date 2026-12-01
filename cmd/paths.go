package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"punchlist/config"
)

func punchlistRoot() (string, error) {
	return config.FindPunchlistRoot()
}

func tasksDir() (string, error) {
	root, err := punchlistRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "tasks"), nil
}

func trashDir() (string, error) {
	root, err := punchlistRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, ".trash"), nil
}

// isPathToken reports an argument that names another scope's folder. A
// title can begin with "/" or "." too ("/people: add the arc view",
// ".gitignore needs a rule"), and was taken for a path, so the create failed
// with "punchlist directory not found" (pin #31). A title has spaces in it;
// a path given to pin does not, unless it is a folder that exists.
func isPathToken(token string) bool {
	if !strings.HasPrefix(token, ".") && !strings.HasPrefix(token, "/") {
		return false
	}
	if !strings.ContainsAny(token, " \t\n") {
		return true
	}
	info, err := os.Stat(token)
	return err == nil && info.IsDir()
}

func extractTargetPath(args []string) (string, []string) {
	if len(args) == 0 {
		return "", args
	}
	if isPathToken(args[0]) {
		return args[0], args[1:]
	}
	if len(args) > 1 && isPathToken(args[1]) {
		stateCatalog, err := loadStateCatalog()
		if err == nil && stateCatalog != nil {
			if _, ok := stateCatalog.Resolve(args[0]); ok {
				remaining := append([]string{args[0]}, args[2:]...)
				return args[1], remaining
			}
		}
	}
	return "", args
}

func punchlistRootFromPath(path string) (string, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("could not resolve path: %w", err)
	}
	info, err := os.Stat(filepath.Join(absPath, config.PunchlistDir))
	if err != nil {
		if os.IsNotExist(err) {
			return "", config.ErrPunchlistNotFound
		}
		return "", fmt.Errorf("could not access %s: %w", config.PunchlistDir, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s exists but is not a directory at %s", config.PunchlistDir, absPath)
	}
	return absPath, nil
}

func withWorkingDir(dir string, fn func() error) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	if err := os.Chdir(dir); err != nil {
		return err
	}
	defer os.Chdir(cwd)
	return fn()
}
