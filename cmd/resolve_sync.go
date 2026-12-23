package cmd

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"punchlist/task"
)

// Repairing a Syncthing conflict copy (pin #75). Two machines wrote one
// ticket apart, Syncthing kept one as the ticket and set the other beside it.
// Both are whole tickets, so the structural merge (pin #60) can put them back
// together. There is no common ancestor: entries and set members from both
// sides are kept (so a note removed on one side only comes back), and a field
// the two disagree on goes to the side that acted later, written to the log.

const syncMarker = ".sync-conflict-"

// syncCopiesByTicket maps each live ticket path under tasks/ to its copies,
// oldest name first.
func syncCopiesByTicket(tasksPath string) (map[string][]string, error) {
	out := map[string][]string{}
	err := filepath.WalkDir(tasksPath, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		name := d.Name()
		at := strings.Index(name, syncMarker)
		// Syncthing's own in-flight temp files are dotfiles
		if at < 0 || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".md") {
			return nil
		}
		live := filepath.Join(filepath.Dir(path), name[:at]+".md")
		out[live] = append(out[live], path)
		return nil
	})
	for _, copies := range out {
		sort.Strings(copies)
	}
	return out, err
}

// plainFields are the frontmatter values the merge settles without writing
// the losing one into the log.
func plainFields(t *task.Task) map[string]string {
	out := map[string]string{
		"milestone": t.Milestone, "component": t.Component, "resolution": t.Resolution,
		"from": t.From,
	}
	if t.DuplicateOf != "" {
		out["duplicate_of"] = t.DuplicateOf
	}
	for k, v := range t.Meta {
		out["meta "+k] = fmt.Sprint(v)
	}
	return out
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// syncMerge is what folding the copies into the ticket produced.
type syncMerge struct {
	mergeResult
	Lost []string // plain fields where one side's value did not survive
}

// mergeSyncCopies returns the ticket holding everything the live file and its
// copies hold. It writes nothing.
func mergeSyncCopies(live string, copies []string) (*syncMerge, error) {
	for _, p := range append([]string{live}, copies...) {
		if info, err := os.Lstat(p); err == nil && !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a regular file; pin does not write through a link", p)
		}
	}
	text, err := os.ReadFile(live)
	if err != nil {
		return nil, fmt.Errorf("the ticket the copy belongs to is not there (deleted or renamed on one side): %w", err)
	}
	all := &syncMerge{mergeResult: mergeResult{Text: text}}
	for _, c := range copies {
		other, err := os.ReadFile(c)
		if err != nil {
			return nil, err
		}
		mine, err := parseForMerge(all.Text, filepath.Base(live))
		if err != nil {
			return nil, err
		}
		theirs, err := parseForMerge(other, filepath.Base(c))
		if err != nil {
			return nil, err
		}
		if !mine.CreatedAt.Equal(theirs.CreatedAt) {
			return nil, fmt.Errorf("%s was created at another time, so it is a different task that came to share the name", c)
		}
		res, err := mergeTicket(nil, all.Text, other)
		if err != nil {
			return nil, err
		}
		if len(res.Conflicts) > 0 {
			return nil, fmt.Errorf("both sides rewrote %s differently, which no rule can settle; edit the ticket to match %s first", strings.Join(res.Conflicts, ", "), c)
		}
		all.Text = res.Text
		merged, err := parseForMerge(res.Text, "the merged ticket")
		if err != nil {
			return nil, err
		}
		kept := plainFields(merged)
		for _, side := range []*task.Task{mine, theirs} {
			for name, v := range plainFields(side) {
				if v != "" && v != kept[name] {
					all.Lost = append(all.Lost, fmt.Sprintf("%s %s overruled by %s", name, v, orNone(kept[name])))
				}
			}
		}
		all.Overruled = append(all.Overruled, res.Overruled...)
	}
	return all, nil
}

// freeName is path, or path with a number added when something is there:
// two folders can hold copies of the same name.
func freeName(path string) string {
	dest := path
	for n := 2; ; n++ {
		if _, err := os.Lstat(dest); os.IsNotExist(err) {
			return dest
		}
		dest = fmt.Sprintf("%s.%d.md", strings.TrimSuffix(path, ".md"), n)
	}
}

func runResolveSync(args []string) {
	want := map[int]bool{}
	if len(args) > 0 {
		ids, err := parseTaskIDs(args)
		if err != nil {
			failf("Invalid task IDs: %v\n", err)
			return
		}
		for _, id := range ids {
			want[id] = true
		}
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
		found, err := syncCopiesByTicket(filepath.Join(root, "tasks"))
		if err != nil {
			return err
		}
		var lives []string
		for live := range found {
			if len(want) > 0 {
				t, err := loadTask(live)
				if err != nil {
					t, err = loadTask(found[live][0])
				}
				if err == nil && !want[t.ID] {
					continue
				}
			}
			lives = append(lives, live)
		}
		sort.Strings(lives)
		if len(lives) == 0 {
			fmt.Println("No conflict copies.")
			return nil
		}
		kept := filepath.Join(localStateDir(root), "conflicts")
		for _, live := range lives {
			name := filepath.Base(live)
			res, err := mergeSyncCopies(live, found[live])
			if err != nil {
				failf("%s: left as it is: %v\n", name, err)
				continue
			}
			if err := os.MkdirAll(kept, 0o755); err != nil {
				return err
			}
			if err := writeFileAtomic(live, res.Text); err != nil {
				return err
			}
			if len(res.Lost) > 0 {
				t, err := loadTask(live)
				if err != nil {
					return err
				}
				for _, l := range res.Lost {
					addLog(t, "Merge: "+l+" [by merge]")
					fmt.Printf("%s: %s (recorded in its log)\n", name, l)
				}
				if err := t.Write(live); err != nil {
					return err
				}
			}
			for _, c := range found[live] {
				dest := freeName(filepath.Join(kept, filepath.Base(c)))
				if err := os.Rename(c, dest); err != nil {
					return err
				}
				fmt.Printf("%s: merged; the copy is now %s\n", name, dest)
			}
			reportMerge(os.Stdout, name, &res.mergeResult)
		}
		return nil
	})
	if err != nil {
		failf("Error: %v\n", err)
	}
}
