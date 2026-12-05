package cmd

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"punchlist/config"
	"punchlist/task"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

// renumber repairs duplicate task ids (pin #49).
//
// A store shared between hosts can still collide when sync is stalled: each
// host allocates above the highest id IT can see (1.3.5's disk floor), and
// neither can see the other's file until sync resumes. Observed 2026-10-23 in
// the notebook root: futhark's 271 (an open ticket) and the Mac's 271 (a DONE
// log entry created while Mac Syncthing was down). Every by-id command on 271
// then refuses as ambiguous, so the open ticket was unreachable. `pin doctor`
// (duplicate_id) and the fleet pin_scope_integrity sensor already DETECT this;
// renumber is the repair.

type renumberMove struct {
	oldPath string
	newPath string
	oldID   int
	newID   int
	reason  string
	// convert is set where numbers are local: the file has no business
	// holding a shared number any more, so instead of a new shared number it
	// gets a key-named file and a local number
	convert bool
	key     string
}

func newRenumberCmd() *cobra.Command {
	var collisions, dryRun bool
	cmd := &cobra.Command{
		Use:   "renumber [task-file]",
		Short: "Give a task file a fresh id (repairs duplicate ids from synced stores)",
		Long: "Move one task file to the next free id, or with --collisions repair every duplicate id " +
			"in the scope: in each group the earliest-created task keeps the id and the others move to " +
			"fresh ids. The task's frontmatter and filename are rewritten together and its ## Log records " +
			"old -> new, so references elsewhere can be fixed by hand. A task file is named by path, or by " +
			"bare filename inside this scope's tasks/ (an ambiguous id cannot name one). --dry-run prints " +
			"the plan and changes nothing.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if collisions == (len(args) == 1) {
				return fmt.Errorf("give exactly one of: a task file, or --collisions")
			}
			root, err := config.FindPunchlistRoot()
			if err != nil {
				if printNotPunchlistError(err) {
					return nil
				}
				return err
			}
			return withProjectWriteLock(root, func() error {
				moves, err := planRenumber(args, collisions)
				if err != nil {
					return err
				}
				// two migrated tasks claiming one legacy number (pin #59): the
				// keeper stays as it is and the others give the claim up, so
				// every checkout that numbers them from here on agrees
				var claims [][]checkedTask
				if collisions {
					claims = legacyClaimGroups(root)
				}
				for _, group := range claims {
					keeper := group[0]
					for _, ct := range group[1:] {
						verb := "Dropped"
						if dryRun {
							verb = "Would drop"
						}
						fmt.Printf("%s the claim on legacy number %d from %s (%s keeps it)\n", verb, keeper.tsk.LegacyID, ct.rel, keeper.rel)
						if dryRun {
							continue
						}
						t, err := task.Parse(ct.path)
						if err != nil {
							return err
						}
						addLog(t, fmt.Sprintf("legacy number %d given up: %s also claimed it and keeps it", t.LegacyID, filepath.Base(keeper.path)))
						t.LegacyID = 0
						if err := t.Write(ct.path); err != nil {
							return err
						}
					}
				}
				if len(moves) == 0 {
					if len(claims) == 0 {
						fmt.Println("No duplicate ids.")
					}
					return nil
				}
				for _, m := range moves {
					verb := "Renumbered"
					if dryRun {
						verb = "Would renumber"
					}
					if m.convert {
						verb = "Converted to a key-named task"
						if dryRun {
							verb = "Would convert to a key-named task"
						}
					}
					fmt.Printf("%s %d -> %d: %s (%s)\n", verb, m.oldID, m.newID, filepath.Base(m.oldPath), m.reason)
					if dryRun {
						continue
					}
					if err := applyRenumber(m); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
	cmd.Flags().BoolVar(&collisions, "collisions", false, "repair every duplicate id (the earliest-created task keeps it)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print the plan, change nothing")
	return cmd
}

// planRenumber decides every move before any file changes, allocating ids in order above both the
// cached next_id and the highest id on disk (tasks/ and .trash/), the same floor creation uses.
func planRenumber(args []string, collisions bool) ([]renumberMove, error) {
	tasksPath, err := tasksDir()
	if err != nil {
		return nil, err
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		return nil, err
	}
	idWidth := idWidthFromConfig(cfg)
	next := cfg.NextID
	if floor := maxOnDiskID(tasksPath) + 1; floor > next {
		next = floor
	}

	type victim struct {
		path   string
		reason string
	}
	// Where numbers are local, a numbered file is repaired by giving it a
	// key, not another shared number: a shared number picked from this
	// checkout's view would collide somewhere else.
	root := filepath.Dir(tasksPath)
	local := indexInUse(root)
	if local {
		next = nextLocalNumber(root)
	}
	var victims []victim
	if collisions {
		groups, err := duplicateIDGroups(tasksPath)
		if err != nil {
			return nil, err
		}
		claimed := map[string]bool{}
		for _, g := range groups {
			keeper := filepath.Base(g[0].Path)
			for _, t := range g[1:] {
				victims = append(victims, victim{t.Path, "id collision; " + keeper + " keeps it"})
				claimed[t.Path] = true
			}
		}
		if local {
			// a numbered file whose number this checkout already gave to a
			// key-named task (it arrived from a branch older than the switch)
			ix := scopeIndex(root)
			for _, f := range listTaskFiles(root) {
				n := leadingTaskID(filepath.Base(f))
				if n == 0 || claimed[f] {
					continue
				}
				if key, taken := ix.byNum[n]; taken {
					if sameLegacyTask(f, key) {
						continue // the same task, mid-migration or put back by git: `pin keys --apply` finishes it
					}
					victims = append(victims, victim{f, fmt.Sprintf("its shared number %d is this checkout's number for %s", n, key)})
				}
			}
		}
	} else {
		p, err := resolveTaskFileArg(args[0], tasksPath)
		if err != nil {
			return nil, err
		}
		victims = append(victims, victim{p, "renumbered by request"})
	}

	moves := make([]renumberMove, 0, len(victims))
	for _, v := range victims {
		t, err := loadTask(v.path)
		if err != nil {
			return nil, fmt.Errorf("cannot parse %s: %w", v.path, err)
		}
		// a task named by key has no shared number to change: its number is
		// this checkout's own, and renaming the file to NNN-slug.md would
		// write that local number into a shared file
		if t.LocalNumber || !numberedName(filepath.Base(v.path)) {
			return nil, fmt.Errorf("%s is named by key and numbered locally; it has no shared number to change", filepath.Base(v.path))
		}
		if local {
			key := strings.ToLower(t.Key)
			if key != "" && !validKey(key) {
				return nil, fmt.Errorf("%s holds a key (%q) that is not one pin writes, and the file would be named by it; repair the key first", v.path, t.Key)
			}
			if key == "" {
				if key, err = mintKey(tasksPath); err != nil {
					return nil, err
				}
			}
			keyPath := filepath.Join(filepath.Dir(v.path), fmt.Sprintf("%s-%s.md", key, compactSuffix(filepath.Base(v.path), t.Title)))
			if _, err := os.Stat(keyPath); err == nil {
				return nil, fmt.Errorf("refusing to overwrite %s", keyPath)
			}
			moves = append(moves, renumberMove{oldPath: v.path, newPath: keyPath, oldID: leadingTaskID(filepath.Base(v.path)), newID: next, reason: v.reason, convert: true, key: key})
			next++
			continue
		}
		newPath := compactTargetPath(filepath.Dir(v.path), t, compactSuffix(filepath.Base(v.path), t.Title), next, idWidth)
		if _, err := os.Stat(newPath); err == nil {
			return nil, fmt.Errorf("refusing to overwrite %s", newPath)
		}
		moves = append(moves, renumberMove{oldPath: v.path, newPath: newPath, oldID: t.ID, newID: next, reason: v.reason})
		next++
	}
	return moves, nil
}

// applyRenumber renames first, then rewrites the frontmatter in place. A crash between the two
// leaves a filename/frontmatter mismatch that `pin doctor` reports as id_mismatch, never a silent
// second copy.
func applyRenumber(m renumberMove) error {
	if m.convert {
		return applyConvert(m)
	}
	t, err := loadTask(m.oldPath)
	if err != nil {
		return err
	}
	if err := os.Rename(m.oldPath, m.newPath); err != nil {
		return fmt.Errorf("failed to move %s: %w", m.oldPath, err)
	}
	t.ID = m.newID
	t.Path = m.newPath
	addLog(t, fmt.Sprintf("renumbered id from %d to %d (%s)", m.oldID, m.newID, m.reason))
	if err := t.Write(m.newPath); err != nil {
		return fmt.Errorf("moved to %s but failed to rewrite its id: %w", m.newPath, err)
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		return err
	}
	if cfg.NextID <= m.newID {
		cfg.NextID = m.newID + 1
		if err := config.SaveConfig(cfg); err != nil {
			return fmt.Errorf("failed to save config: %w", err)
		}
	}
	return nil
}

// duplicateIDGroups returns each set of task files sharing a filename id (the key findTaskFile
// resolves by), earliest-created first; ties break on path so the plan is deterministic.
func duplicateIDGroups(tasksPath string) ([][]*task.Task, error) {
	byID := map[int][]*task.Task{}
	err := filepath.WalkDir(tasksPath, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".md") {
			return nil
		}
		id := leadingTaskID(d.Name())
		if id == 0 {
			return nil
		}
		t, perr := loadTask(path)
		if perr != nil {
			return fmt.Errorf("cannot parse %s: %w", path, perr)
		}
		byID[id] = append(byID[id], t)
		return nil
	})
	if err != nil {
		return nil, err
	}
	ids := make([]int, 0, len(byID))
	for id, g := range byID {
		if len(g) > 1 {
			ids = append(ids, id)
		}
	}
	sort.Ints(ids)
	groups := make([][]*task.Task, 0, len(ids))
	for _, id := range ids {
		g := byID[id]
		sort.Slice(g, func(i, j int) bool {
			if !g[i].CreatedAt.Equal(g[j].CreatedAt) {
				return g[i].CreatedAt.Before(g[j].CreatedAt)
			}
			return g[i].Path < g[j].Path
		})
		groups = append(groups, g)
	}
	return groups, nil
}

// resolveTaskFileArg accepts a path, or a bare filename inside tasks/, and refuses anything
// outside this scope's tasks directory.
func resolveTaskFileArg(arg string, tasksPath string) (string, error) {
	cand := arg
	if !filepath.IsAbs(cand) && !strings.ContainsRune(cand, os.PathSeparator) {
		cand = filepath.Join(tasksPath, cand)
	}
	abs, err := filepath.Abs(cand)
	if err != nil {
		return "", err
	}
	absTasks, err := filepath.Abs(tasksPath)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(absTasks, abs)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("%s is not a task file in %s", arg, tasksPath)
	}
	info, err := os.Stat(abs)
	if err != nil || info.IsDir() || !strings.HasSuffix(abs, ".md") {
		return "", fmt.Errorf("%s is not a task file", arg)
	}
	return abs, nil
}

// applyConvert turns a numbered file into a key-named one where numbers are
// local. Rename first, then rewrite, then record the number: an interruption
// leaves a key-named file that the next command numbers by itself.
//
// Other tasks that depended on the old shared number are repointed to the
// key, but only when that number named exactly one file. If two files held
// it, which one a dependency meant cannot be known, and it is left alone for
// `pin doctor` to report.
func applyConvert(m renumberMove) error {
	root, err := punchlistRoot()
	if err != nil {
		return err
	}
	holders := 0
	for _, f := range listTaskFiles(root) {
		if leadingTaskID(filepath.Base(f)) == m.oldID {
			holders++
		}
	}
	t, err := task.Parse(m.oldPath) // as written: no local view mixed in
	if err != nil {
		return err
	}
	if err := os.Rename(m.oldPath, m.newPath); err != nil {
		return fmt.Errorf("failed to move %s: %w", m.oldPath, err)
	}
	t.Key = m.key
	t.ID = m.newID
	t.LocalNumber = true
	t.Path = m.newPath
	addLog(t, fmt.Sprintf("converted from shared number %d to key %s (%s)", m.oldID, m.key, m.reason))
	if err := t.Write(m.newPath); err != nil {
		return fmt.Errorf("moved to %s but failed to rewrite it: %w", m.newPath, err)
	}
	if err := recordLocalNumber(root, m.newID, m.key); err != nil {
		return err
	}
	resetKeyScanCache()
	if holders != 1 {
		return nil
	}
	for _, f := range listTaskFiles(root) {
		dep, err := task.Parse(f)
		if err != nil {
			continue
		}
		kept := dep.DependsOn[:0:0]
		hit := false
		for _, n := range dep.DependsOn {
			if n == m.oldID {
				hit = true
				continue
			}
			kept = append(kept, n)
		}
		fromHit := dep.From == strconv.Itoa(m.oldID)
		if fromHit {
			dep.From = m.key
			addLog(dep, fmt.Sprintf("from: shared number %d repointed to key %s", m.oldID, m.key))
		}
		if !hit && !fromHit {
			continue
		}
		if !hit {
			if err := dep.Write(f); err != nil {
				return fmt.Errorf("converted %s but could not repoint %s: %w", m.newPath, f, err)
			}
			continue
		}
		dep.DependsOn = kept
		dep.DependsOnKeys = append(dep.DependsOnKeys, m.key)
		addLog(dep, fmt.Sprintf("dependency on shared number %d repointed to key %s", m.oldID, m.key))
		if err := dep.Write(f); err != nil {
			return fmt.Errorf("converted %s but could not repoint %s: %w", m.newPath, f, err)
		}
	}
	return nil
}

// numberedName reports a file named NNN-slug.md, 000 included (leadingTaskID
// cannot tell a name numbered zero from one with no number).
func numberedName(name string) bool {
	head := strings.SplitN(strings.TrimSuffix(name, ".md"), "-", 2)[0]
	return head != "" && strings.Trim(head, "0123456789") == ""
}
