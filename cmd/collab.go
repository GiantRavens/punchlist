package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// collabSettings are a scope's collaboration settings, kept in
// .punchlist/collab.yaml.
//
// They live in a file of their own, not in config.yaml, because pin 1.3.10
// and earlier rewrite config.yaml from a struct on every create and silently
// drop any field they do not know. A dropped default_visibility would send
// the next new ticket to the shared folder. A file older pins have never
// heard of, they leave alone.
type collabSettings struct {
	// KeysSince is when key minting was switched on; nil means off.
	KeysSince *time.Time `yaml:"keys_since,omitempty"`
	// Sharing is true once `pin share --init` has prepared the scope:
	// tasks/ is meant to be tracked and tasks/private/ is ignored.
	Sharing bool `yaml:"sharing,omitempty"`
	// DefaultVisibility is where a new ticket is born in a sharing scope:
	// "private" or "shared". Empty reads as private.
	DefaultVisibility string `yaml:"default_visibility,omitempty"`
	// LocalNumbers is true when new tasks are named by key and numbered by
	// each checkout (the .punchlist/local/index), not by a shared counter.
	LocalNumbers bool `yaml:"local_numbers,omitempty"`
	// MinPin is the oldest pin that may write this scope. Keys and sharing
	// set it, because an older pin strips keys and knows nothing of the
	// private folder. Pins from 1.4.0 on refuse to write a scope that asks
	// for a newer one; 1.3.x cannot be made to check, which `pin doctor`
	// covers after the fact (key_missing).
	MinPin string `yaml:"min_pin,omitempty"`
	// Triage is on when tickets from anyone but a maintainer are born
	// PROPOSED (pin #63). TriageSince is when it was switched on: `pin doctor`
	// judges only tickets made after it.
	Triage      bool       `yaml:"triage,omitempty"`
	TriageSince *time.Time `yaml:"triage_since,omitempty"`
	// Maintainers are the actors who accept tickets: a bare name matches
	// that person on any host.
	Maintainers []string `yaml:"maintainers,omitempty"`
	// Extra keeps settings a newer pin wrote, so this one puts them back.
	Extra map[string]interface{} `yaml:",inline"`
}

// collabMinPin is the first pin that understands keys and sharing.
const collabMinPin = "1.4.0"

// versionTuple reads the leading dotted integers of a version string.
func versionTuple(v string) []int {
	var out []int
	for _, part := range strings.Split(strings.TrimPrefix(strings.TrimSpace(v), "v"), ".") {
		n := 0
		digits := 0
		for _, r := range part {
			if r < '0' || r > '9' {
				break
			}
			n = n*10 + int(r-'0')
			digits++
		}
		if digits == 0 {
			break
		}
		out = append(out, n)
	}
	return out
}

// versionLess reports a < b for dotted versions; missing parts read as 0.
func versionLess(a, b string) bool {
	x, y := versionTuple(a), versionTuple(b)
	for i := 0; i < len(x) || i < len(y); i++ {
		var xi, yi int
		if i < len(x) {
			xi = x[i]
		}
		if i < len(y) {
			yi = y[i]
		}
		if xi != yi {
			return xi < yi
		}
	}
	return false
}

// checkMinPin refuses to write a scope that asks for a newer pin than this
// one. A development build (no version stamped in) is trusted.
func checkMinPin(root string) error {
	c, err := loadCollab(root)
	if err != nil {
		return err
	}
	if c.MinPin == "" || len(versionTuple(Version)) == 0 {
		return nil
	}
	if versionLess(Version, c.MinPin) {
		return fmt.Errorf("this scope needs pin %s or later to write (this is %s); upgrade pin, then retry", c.MinPin, Version)
	}
	return nil
}

const (
	collabFileName    = "collab.yaml"
	visibilityPrivate = "private"
	visibilityShared  = "shared"
	privateDirName    = "private"
	localDirName      = "local"
)

func collabPath(root string) string {
	return filepath.Join(root, ".punchlist", collabFileName)
}

// loadCollab reads the scope's collaboration settings. A missing file is the
// normal case for a scope that uses none of them and yields the zero value.
func loadCollab(root string) (collabSettings, error) {
	var c collabSettings
	raw, err := os.ReadFile(collabPath(root))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return c, nil
		}
		return c, fmt.Errorf("reading %s: %w", collabPath(root), err)
	}
	if err := yaml.Unmarshal(raw, &c); err != nil {
		return c, fmt.Errorf("parsing %s: %w", collabPath(root), err)
	}
	return c, nil
}

// saveCollab writes the settings atomically, or removes the file when there
// is nothing left to say.
func saveCollab(root string, c collabSettings) error {
	path := collabPath(root)
	if c.KeysSince == nil && !c.Sharing && !c.LocalNumbers && c.DefaultVisibility == "" && c.MinPin == "" && !c.Triage && len(c.Maintainers) == 0 && len(c.Extra) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	raw, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// keysEnabled reports whether new tasks in the scope at root get a key. An
// unreadable settings file reads as off: minting is never forced by a guess.
func keysEnabled(root string) bool {
	c, err := loadCollab(root)
	return err == nil && c.KeysSince != nil
}

// keysBeganAt is when minting was switched on, zero if it is off.
func keysBeganAt(root string) time.Time {
	c, err := loadCollab(root)
	if err != nil || c.KeysSince == nil {
		return time.Time{}
	}
	return *c.KeysSince
}

// setKeysEnabled switches minting. Turning on an already-on scope keeps the
// original start time.
func setKeysEnabled(root string, on bool) error {
	c, err := loadCollab(root)
	if err != nil {
		return err
	}
	if !on {
		c.KeysSince = nil
		if !c.Sharing {
			c.MinPin = ""
		}
		return saveCollab(root, c)
	}
	if c.KeysSince != nil {
		return nil
	}
	now := time.Now().UTC().Truncate(time.Second)
	c.KeysSince = &now
	if c.MinPin == "" || versionLess(c.MinPin, collabMinPin) {
		c.MinPin = collabMinPin
	}
	return saveCollab(root, c)
}

// setLocalNumbers turns local numbers on for a scope, with the keys they
// depend on. There is no off switch: tasks named by key have no shared
// number to go back to.
func setLocalNumbers(root string) error {
	if err := setKeysEnabled(root, true); err != nil {
		return err
	}
	c, err := loadCollab(root)
	if err != nil {
		return err
	}
	if c.LocalNumbers {
		return nil
	}
	c.LocalNumbers = true
	if c.MinPin == "" || versionLess(c.MinPin, collabMinPin) {
		c.MinPin = collabMinPin
	}
	return saveCollab(root, c)
}

// migratedKeysSince is the keys_since a migration writes. It is a constant,
// not a clock reading or anything taken from the tasks: two checkouts that
// migrate apart must write the same settings file, even when one of them
// holds a task the other has not seen. It also says the right thing: in a
// migrated scope every task has a key, whenever it was created.
var migratedKeysSince = time.Unix(0, 0).UTC()

// setMigratedKeysSince turns minting on for a migrated scope. A scope
// already minting keeps its own start.
func setMigratedKeysSince(root string) error {
	c, err := loadCollab(root)
	if err != nil {
		return err
	}
	if c.KeysSince != nil {
		return nil
	}
	since := migratedKeysSince
	c.KeysSince = &since
	if c.MinPin == "" || versionLess(c.MinPin, collabMinPin) {
		c.MinPin = collabMinPin
	}
	return saveCollab(root, c)
}
