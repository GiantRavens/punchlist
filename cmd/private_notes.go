package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"punchlist/task"
)

// Private notes on a shared ticket (pin #67). Visibility is by location and
// so all or nothing: one sensitive detail (a bucket name, an internal host,
// a customer) would force a whole ticket private, or tempt its author to put
// the detail in a ticket that travels. A private note is the place for it.
//
// The notes of a ticket live in a file beside the private tickets,
// tasks/private/notes/<key>.notes, named by the ticket's key so they stay
// attached through a rename, a `pin share` or `pin private`, and a merge.
// They are never copied into the ticket. git ignores the folder, the commit
// guard refuses it if forced, and the file is not a .md, so nothing that
// walks tasks/ for tickets takes it for one.

const privateNotesDir = "notes"

// validKey reports whether a key read from a ticket is one pin could have
// written: letters and digits of the key alphabet, nothing else. A key is
// used to build file names, and a ticket can arrive by a pull from anyone:
// "../../x" must never reach a path.
func validKey(key string) bool {
	key = strings.ToLower(key)
	return len(key) >= keyLength && len(key) <= 32 && isKeyShaped(key)
}

func privateNotesPath(root, key string) string {
	return filepath.Join(privateTasksDir(root), privateNotesDir, strings.ToLower(key)+".notes")
}

// privateNotesFor checks that a ticket can carry private notes and returns
// the scope root and the ticket's key. write is true when a note is about to
// be written: then the folder must really be one git will not pick up.
func privateNotesFor(t *task.Task, write bool) (root, key string, err error) {
	root, err = punchlistRoot()
	if err != nil {
		return "", "", err
	}
	if _, sharing := sharingScope(root); !sharing {
		return "", "", fmt.Errorf("private notes need a sharing scope, where tasks/private/ is kept out of git; run `pin share --init` first")
	}
	if t.Key == "" {
		return "", "", fmt.Errorf("this ticket has no key to attach private notes to; run `pin keys --apply`")
	}
	if !validKey(t.Key) {
		return "", "", fmt.Errorf("this ticket's key (%q) is not a key pin writes, and a notes file is named by the key; `pin doctor` reports invalid_key", t.Key)
	}
	if write {
		if _, gitErr := gitTopLevel(root); gitErr == nil {
			probe := filepath.ToSlash(filepath.Join("tasks", privateDirName, privateNotesDir, "probe.notes"))
			if gitIgnoreRule(root, probe) == "" {
				return "", "", fmt.Errorf("tasks/%s/ is not ignored by git here, so a private note would be offered for the next commit; run `pin share --init` to restore the ignore lines", privateDirName)
			}
			// an ignore rule does nothing for a file git already tracks: a
			// notes file someone committed would carry this note out with
			// the next `git commit -a`
			if tracked := trackedPrivatePaths(root); len(tracked) > 0 {
				return "", "", fmt.Errorf("git is tracking %d file(s) under tasks/%s/ (%s), so what is written there is not private. Take them out of git, keeping the files: git rm -r --cached -- tasks/%s", len(tracked), privateDirName, tracked[0], privateDirName)
			}
		}
	}
	return root, strings.ToLower(t.Key), nil
}

// privateNote is one entry of a notes file. A stamped entry is a note pin
// wrote. Anything else (a line someone typed above the first note) is kept
// as it is and written back as it was: pin never drops what it cannot read.
type privateNote struct {
	text    string
	stamped bool
	at      time.Time
}

// parsePrivateNotes reads a notes file's text. A note starts at a line
// shaped like a log line ("- <time>: "); the lines under it, blank ones
// included, belong to it, and lose the two spaces they were indented by.
func parsePrivateNotes(raw string) []privateNote {
	var notes []privateNote
	for _, line := range strings.Split(strings.TrimRight(raw, "\n"), "\n") {
		if m := entryStamp.FindStringSubmatch(line); m != nil {
			n := privateNote{text: strings.TrimPrefix(line, "- "), stamped: true}
			n.at, _ = time.Parse(time.RFC3339Nano, m[1])
			notes = append(notes, n)
			continue
		}
		if len(notes) > 0 && notes[len(notes)-1].stamped {
			notes[len(notes)-1].text += "\n" + strings.TrimPrefix(line, "  ")
			continue
		}
		if len(notes) > 0 {
			notes[len(notes)-1].text += "\n" + line
			continue
		}
		if raw != "" {
			notes = append(notes, privateNote{text: line})
		}
	}
	for i := range notes {
		notes[i].text = strings.TrimRight(notes[i].text, "\n ")
	}
	return notes
}

// conflictCopiesOf lists the copies a file syncer left beside a notes file
// when two machines both added to it while apart.
func conflictCopiesOf(root, key string) []string {
	matches, _ := filepath.Glob(filepath.Join(privateTasksDir(root), privateNotesDir, strings.ToLower(key)+".sync-conflict*.notes"))
	sort.Strings(matches)
	return matches
}

// loadPrivateNotes reads a ticket's notes, with those of any conflict copy
// folded in (each note once, in time order): a syncer's copy holds notes a
// person wrote, and they must not sit unseen in a file nothing reads.
func loadPrivateNotes(root, key string) []privateNote {
	if !validKey(key) {
		return nil
	}
	raw, _ := os.ReadFile(privateNotesPath(root, key))
	notes := parsePrivateNotes(string(raw))
	copies := conflictCopiesOf(root, key)
	if len(copies) == 0 {
		return notes
	}
	have := map[string]bool{}
	for _, n := range notes {
		have[n.text] = true
	}
	for _, path := range copies {
		extra, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		for _, n := range parsePrivateNotes(string(extra)) {
			if !have[n.text] {
				have[n.text] = true
				notes = append(notes, n)
			}
		}
	}
	sort.SliceStable(notes, func(i, j int) bool {
		if notes[i].stamped != notes[j].stamped {
			return !notes[i].stamped // what leads the file stays leading it
		}
		return notes[i].at.Before(notes[j].at)
	})
	return notes
}

// readPrivateNotes returns the text of a ticket's private notes, oldest
// first. A scope that does not share has none.
func readPrivateNotes(root, key string) []string {
	var out []string
	for _, n := range loadPrivateNotes(root, key) {
		out = append(out, n.text)
	}
	return out
}

// writePrivateNotes replaces a ticket's notes file, and removes the conflict
// copies whose notes it now holds.
func writePrivateNotes(root, key string, notes []privateNote) error {
	if !validKey(key) {
		return fmt.Errorf("%q is not a key", key)
	}
	path := privateNotesPath(root, key)
	if len(notes) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	} else {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		var b strings.Builder
		for _, n := range notes {
			if !n.stamped {
				b.WriteString(n.text + "\n")
				continue
			}
			// lines under the first are indented, so one that starts
			// with "- " is not read back as another note
			b.WriteString("- " + strings.ReplaceAll(n.text, "\n", "\n  ") + "\n")
		}
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, []byte(b.String()), 0600); err != nil {
			return err
		}
		if err := os.Rename(tmp, path); err != nil {
			os.Remove(tmp)
			return err
		}
	}
	for _, c := range conflictCopiesOf(root, key) {
		_ = os.Remove(c)
	}
	return nil
}

// addPrivateNote appends a note, stamped and signed like a log line. The
// signature goes on the note's first line, where a log line has it.
func addPrivateNote(root, key, text string) error {
	text = strings.Trim(text, "\n")
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("the note is empty")
	}
	now := time.Now()
	first, rest, more := strings.Cut(text, "\n")
	entry := strings.TrimPrefix(formatLogEntry(now, strings.TrimSpace(first), currentActor()), "- ")
	if more {
		entry += "\n" + strings.TrimRight(rest, "\n ")
	}
	notes := append(loadPrivateNotes(root, key), privateNote{text: entry, stamped: true, at: now})
	return writePrivateNotes(root, key, notes)
}

// removePrivateNote drops the nth note (1-based) and returns it.
func removePrivateNote(root, key string, index int) (string, error) {
	notes := loadPrivateNotes(root, key)
	if index < 1 || index > len(notes) {
		return "", fmt.Errorf("no private note %d (this ticket has %d)", index, len(notes))
	}
	removed := notes[index-1].text
	notes = append(notes[:index-1], notes[index:]...)
	return removed, writePrivateNotes(root, key, notes)
}

// privateNoteKeys lists the keys that have a notes file in this scope, a
// syncer's conflict copy counting for the key it is a copy of.
func privateNoteKeys(root string) map[string]bool {
	keys := map[string]bool{}
	entries, err := os.ReadDir(filepath.Join(privateTasksDir(root), privateNotesDir))
	if err != nil {
		return keys
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".notes") {
			continue
		}
		key := strings.TrimSuffix(name, ".notes")
		if i := strings.Index(key, ".sync-conflict"); i >= 0 {
			key = key[:i]
		}
		keys[key] = true
	}
	return keys
}

// trackedPrivatePaths lists what git tracks under the scope's private
// folder. There should be nothing: ignore rules keep new files out, but a
// file committed by someone (forced, or before the scope shared) stays
// tracked, and every later change to it is a change git will commit.
func trackedPrivatePaths(root string) []string {
	out, err := git(root, "ls-files", "-z", "--", "tasks/"+privateDirName)
	if err != nil {
		return nil
	}
	var paths []string
	for _, p := range strings.Split(out, "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths
}

// stripControl removes the characters that make a terminal do things: the
// escape that starts a colour or cursor sequence, and the other control
// codes. Tabs and line ends stay. A ticket's text can come from anyone.
func stripControl(s string) string {
	clean := true
	for i := 0; i < len(s); i++ {
		// 0xC2 leads every C1 control (U+0080 to U+009F) in UTF-8: send such a
		// string to the rune loop, which tells them from U+00A0 and up
		if c := s[i]; (c < 0x20 && c != '\n' && c != '\t') || c == 0x7f || c == 0xc2 {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
