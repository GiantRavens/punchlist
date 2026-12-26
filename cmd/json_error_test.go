package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The envelope is written as the process ends, so this runs the built binary.
func TestJSONErrorEnvelope(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "pin")
	if out, err := exec.Command("go", "build", "-o", bin, "punchlist").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	project, empty := t.TempDir(), t.TempDir()
	run := func(dir string, args ...string) (stdout, stderr string, status int) {
		c := exec.Command(bin, args...)
		c.Dir = dir
		c.Env = append(os.Environ(), "PUNCHLIST_ROOT=")
		var o, e bytes.Buffer
		c.Stdout, c.Stderr = &o, &e
		err := c.Run()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			status = exit.ExitCode()
		} else if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return o.String(), e.String(), status
	}
	run(project, "init")
	run(project, "todo", "one task")

	for _, c := range []struct {
		dir  string
		code string
		args []string
	}{
		{project, codeNotFound, []string{"show", "--json", "99"}},
		{project, codeNotFound, []string{"show", "--json", "nosuch"}},
		{project, codeUsage, []string{"show", "--json"}},
		{project, codeUsage, []string{"ls", "--json", "--nosuchflag"}},
		{project, codeError, []string{"ls", "--json", "--limit", "-1"}},
		{empty, codeNoProject, []string{"ls", "--json"}},
		{project, codeUsage, []string{"statsu", "--json"}},
	} {
		stdout, stderr, status := run(c.dir, c.args...)
		var got struct {
			Error struct{ Code, Message string }
		}
		if err := json.Unmarshal([]byte(stdout), &got); err != nil {
			t.Errorf("%v: stdout is not one JSON document: %v\n%q", c.args, err, stdout)
			continue
		}
		if got.Error.Code != c.code || got.Error.Message == "" {
			t.Errorf("%v: got %+v, want code %s", c.args, got.Error, c.code)
		}
		if status == 0 || stderr == "" {
			t.Errorf("%v: status %d, stderr %q: a failure keeps both", c.args, status, stderr)
		}
	}

	// without --json, a failure prints nothing on stdout
	if stdout, _, _ := run(project, "show", "99"); stdout != "" {
		t.Errorf("show 99 without --json wrote to stdout: %q", stdout)
	}
	// words after -- are not flags
	if stdout, _, _ := run(project, "show", "--", "--json"); stdout != "" {
		t.Errorf("show -- --json wrote an envelope: %q", stdout)
	}
}
