package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"punchlist/task"
)

// Migration to keys (pin #59). A scope's existing tasks are known by number
// in commits, logs, notes and memory. `pin keys --apply` gives each a key
// without any of those numbers changing meaning:
//
//	phase A  every numbered task gains key: and legacy_id: (its number). The
//	         file keeps its name and its id, so a pin one release older still
//	         lists the scope. `--keys-only` stops here.
//	phase B  the local index is seeded number -> key from the legacy numbers,
//	         then each file is renamed <key>-<slug>.md and loses its id line,
//	         and dependencies on migrated tasks move to depends_on_keys.
//
// Keys are derived (legacyKey), not drawn, so the same scope migrated in two
// places comes out the same. Every step can be repeated: a run that was
// interrupted is finished by running it again.

// keyMigration is the plan for one task.
type keyMigration struct {
	path    string // where the file is now
	newPath string // where phase B leaves it (path itself under --keys-only)
	id      int    // its shared number, which becomes legacy_id
	key     string
	minted  bool // the key is new; false when the task already had one
	stamp   bool // phase A has work: key or legacy_id is missing
	rename  bool // phase B has work: the file is still named by number
	strip   bool // phase B has work: the file still holds an id line
}

// keyMigrationPlan is the plan for a scope.
type keyMigrationPlan struct {
	root     string
	keysOnly bool
	moves    []keyMigration
	keyOf    map[int]string // legacy number -> key, for every migrated task
	// repoint lists files (migrated or not) whose depends_on names a
	// migrated number, with the numbers that will move to depends_on_keys
	repoint map[string][]int
}

// planKeyMigration reads the scope and decides everything before any file
// changes. It refuses a scope whose numbers are not sound, naming the repair:
// migrating would freeze the fault into legacy_id.
func planKeyMigration(root string, keysOnly bool) (*keyMigrationPlan, error) {
	plan := &keyMigrationPlan{root: root, keysOnly: keysOnly, keyOf: map[int]string{}, repoint: map[string][]int{}}
	tasksPath := filepath.Join(root, "tasks")

	taken := map[string]bool{}
	for _, dir := range []string{tasksPath, filepath.Join(root, ".trash")} {
		for _, kt := range scanKeys(dir) {
			taken[kt.Key] = true
		}
	}

	type parsed struct {
		path string
		t    *task.Task
	}
	var all []parsed
	var lenient []string
	holders := map[int][]string{}
	for _, f := range listTaskFiles(root) {
		t, err := task.Parse(f) // as written: no local view mixed in
		if err != nil {
			return nil, fmt.Errorf("cannot parse %s (%v); run `pin doctor` and repair it first", f, err)
		}
		all = append(all, parsed{f, t})
		nameID := leadingTaskID(filepath.Base(f))
		head := strings.SplitN(filepath.Base(f), "-", 2)[0]
		if nameID == 0 && head != "" && strings.Trim(head, "0123456789") == "" {
			// a number of zero cannot be a checkout's number: the index
			// counts from one, and legacy_id: 0 reads as none
			return nil, fmt.Errorf("%s has the number 0, which cannot be kept as a legacy number; give it a real one first: pin renumber %s", f, plan.rel(f))
		}

		switch {
		case nameID > 0 && !t.LocalNumber:
			if nameID != t.ID {
				return nil, fmt.Errorf("%s is named for %d but holds id %d; run `pin doctor` and repair it first", f, nameID, t.ID)
			}
			holders[t.ID] = append(holders[t.ID], f)
		case nameID > 0:
			// named by number with the id line gone. Phase B renames before
			// it rewrites, so it never leaves this; a hand edit can, and
			// legacy_id says which number the file had
			if t.LegacyID != nameID {
				return nil, fmt.Errorf("%s is named for %d but holds no id; run `pin doctor` and repair it first", f, nameID)
			}
			holders[nameID] = append(holders[nameID], f)
		case !t.LocalNumber && t.Key != "" && t.LegacyID == t.ID && t.ID > 0:
			// named by key, id line still there: phase B was interrupted
			// after the rename
			holders[t.ID] = append(holders[t.ID], f)
		}
	}
	// A numbered file beside the key-named file of the same task: the
	// migration was partly undone (`git checkout -- tasks` brings the old
	// names back and leaves the new files untracked). Renumbering would mint
	// a second identity for the task; the old copy has to go.
	migrated := map[int]string{}
	twinKey := map[string]string{}
	for _, p := range all {
		if p.t.LocalNumber && p.t.LegacyID > 0 && p.t.Key != "" {
			migrated[p.t.LegacyID] = p.path
			twinKey[p.path] = strings.ToLower(p.t.Key)
		}
	}
	var stale []string
	for id, files := range holders {
		if twin, ok := migrated[id]; ok {
			for _, f := range files {
				if f != twin && sameLegacyTask(f, twinKey[twin]) {
					stale = append(stale, fmt.Sprintf("%s (already migrated as %s)", plan.rel(f), plan.rel(twin)))
				}
			}
		}
	}
	if len(stale) > 0 {
		sort.Strings(stale)
		return nil, fmt.Errorf("%d task(s) are here twice, under the old numbered name and the migrated key name. The migration was partly undone, most likely by git. Decide which copy is current and remove the other (the numbered one, unless the migration is being backed out):\n  %s", len(stale), strings.Join(stale, "\n  "))
	}

	var dup []string
	for id, files := range holders {
		if len(files) > 1 {
			dup = append(dup, fmt.Sprintf("%d (%s)", id, strings.Join(files, ", ")))
		}
	}
	if len(dup) > 0 {
		sort.Strings(dup)
		return nil, fmt.Errorf("a number is held by more than one task: %s; repair with `pin renumber --collisions` first", strings.Join(dup, "; "))
	}

	// read the index as it stands; a plan must not be what first writes one
	ix := newLocalIndex()
	if entries, err := readIndexEntries(indexPath(root)); err == nil {
		for _, e := range entries {
			if _, used := ix.byNum[e.n]; !used {
				ix.add(e.n, e.key)
			}
		}
	}
	ids := make([]int, 0, len(holders))
	for id := range holders {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	byPath := map[string]*task.Task{}
	for _, p := range all {
		byPath[p.path] = p.t
	}
	for _, id := range ids {
		path := holders[id][0]
		t := byPath[path]
		m := keyMigration{path: path, newPath: path, id: id, key: strings.ToLower(t.Key)}
		if m.key != "" && !validKey(m.key) {
			return nil, fmt.Errorf("%s holds a key (%q) that is not one pin writes, and the file would be named by it; run `pin doctor` and repair it first", path, t.Key)
		}
		if m.key == "" {
			m.minted = true
			_, _, created, _ := readIdentity(path)
			// the key this number is already seated under here, if it is one
			// this task derives: a migration undone by git, run again, comes
			// out as it did the first time
			if held, used := ix.byNum[id]; used && sameLegacyTask(path, held) && !taken[held] {
				m.key = held
			} else {
				for salt := 0; ; salt++ {
					m.key = legacyKey(id, created, salt)
					if !taken[m.key] {
						break
					}
				}
			}
			taken[m.key] = true
		}
		if holder, used := ix.byNum[id]; used && holder != m.key {
			return nil, fmt.Errorf("number %d is this checkout's number for %s, and %s also holds it; repair with `pin renumber --collisions` first", id, holder, path)
		}
		m.stamp = t.Key == "" || t.LegacyID != id
		nameID := leadingTaskID(filepath.Base(path))
		if !keysOnly {
			m.rename = nameID > 0
			m.strip = !t.LocalNumber
			if m.rename {
				m.newPath = filepath.Join(filepath.Dir(path), fmt.Sprintf("%s-%s.md", m.key, compactSuffix(filepath.Base(path), t.Title)))
				if _, err := os.Stat(m.newPath); err == nil {
					return nil, fmt.Errorf("refusing to overwrite %s", m.newPath)
				}
			}
		}
		plan.keyOf[id] = m.key
		if m.stamp || m.rename || m.strip {
			plan.moves = append(plan.moves, m)
		}
	}

	// tasks migrated on an earlier run still answer for their old numbers
	for _, p := range all {
		if p.t.LocalNumber && p.t.LegacyID > 0 && p.t.Key != "" {
			if _, known := plan.keyOf[p.t.LegacyID]; !known {
				plan.keyOf[p.t.LegacyID] = strings.ToLower(p.t.Key)
			}
		}
	}
	if !keysOnly {
		for _, p := range all {
			for _, dep := range p.t.DependsOn {
				if _, migrated := plan.keyOf[dep]; migrated {
					plan.repoint[p.path] = append(plan.repoint[p.path], dep)
				}
			}
		}
	}
	// every file the plan would rewrite must be one a rewrite carries over
	rewrites := map[string]bool{}
	for _, m := range plan.moves {
		rewrites[m.path] = true
	}
	for path := range plan.repoint {
		rewrites[path] = true
	}
	for path := range rewrites {
		if byPath[path].ParsedLeniently {
			lenient = append(lenient, plan.rel(path))
		}
	}
	if len(lenient) > 0 {
		sort.Strings(lenient)
		return nil, fmt.Errorf("the frontmatter of %d task(s) is not valid YAML and is read by a fallback that cannot see lists or nested values, so rewriting them would drop tags, dependencies or meta. Repair the frontmatter first (an unquoted colon in a title is the usual cause):\n  %s", len(lenient), strings.Join(lenient, "\n  "))
	}
	return plan, nil
}

// rel is a path as the manifest prints it.
func (p *keyMigrationPlan) rel(path string) string {
	if r, err := filepath.Rel(p.root, path); err == nil {
		return r
	}
	return path
}

// manifest is what the plan will do, one line per change. The dry run prints
// it, and the apply does exactly this.
func (p *keyMigrationPlan) manifest() []string {
	var lines []string
	for _, m := range p.moves {
		how := "key kept"
		if m.minted {
			how = "key new"
		}
		switch {
		case m.rename:
			lines = append(lines, fmt.Sprintf("%d  %s -> %s  (%s, legacy_id %d)", m.id, p.rel(m.path), p.rel(m.newPath), how, m.id))
		case m.strip:
			lines = append(lines, fmt.Sprintf("%d  %s  (finish: drop the id line, legacy_id %d)", m.id, p.rel(m.path), m.id))
		default:
			lines = append(lines, fmt.Sprintf("%d  %s  (%s %s, legacy_id %d, file name unchanged)", m.id, p.rel(m.path), how, m.key, m.id))
		}
	}
	paths := make([]string, 0, len(p.repoint))
	for path := range p.repoint {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		var parts []string
		for _, dep := range p.repoint[path] {
			parts = append(parts, fmt.Sprintf("%d -> %s", dep, p.keyOf[dep]))
		}
		lines = append(lines, fmt.Sprintf("depends_on in %s: %s", p.rel(p.finalPath(path)), strings.Join(parts, ", ")))
	}
	return lines
}

// settingsNotes says what the migration writes besides task files.
func (p *keyMigrationPlan) settingsNotes() []string {
	var notes []string
	if !keysEnabled(p.root) {
		notes = append(notes, "settings: .punchlist/collab.yaml turns key minting on (new tasks are born with a key)")
	}
	if p.keysOnly {
		return notes
	}
	if !localNumbersOn(p.root) {
		notes = append(notes, "settings: .punchlist/collab.yaml switches the scope to local numbers")
	}
	if _, err := gitTopLevel(p.root); err == nil {
		if missing := missingOf(p.root, localStateIgnoreLines); len(missing) > 0 {
			notes = append(notes, "settings: .gitignore gains "+strings.Join(missing, "  "))
		}
	}
	notes = append(notes, fmt.Sprintf("local: .punchlist/local/index (never committed) records %d number(s) for this checkout", len(p.keyOf)))
	return notes
}

// finalPath is where a file will be once the plan has run.
func (p *keyMigrationPlan) finalPath(path string) string {
	for _, m := range p.moves {
		if m.path == path {
			return m.newPath
		}
	}
	return path
}

// migrationStopAfter makes phase B fail after that many files, so a test can
// interrupt a real run. Negative: never.
var migrationStopAfter = -1

// applyKeyMigration carries the plan out. Call under the write lock.
//
// It writes nothing that depends on who runs it or when: no log line, no
// change to updated_at, and a keys_since taken from the tasks themselves. The
// same scope migrated in two checkouts therefore yields the same bytes, and
// the two merge without a conflict. Who migrated, and when, is what the
// commit records.
func applyKeyMigration(p *keyMigrationPlan) error {
	root := p.root

	// phase A: key and legacy_id, in place. The file is whole and readable by
	// an older pin after every single write.
	for _, m := range p.moves {
		if !m.stamp {
			continue
		}
		t, err := task.Parse(m.path)
		if err != nil {
			return err
		}
		t.Key = m.key
		t.LegacyID = m.id
		if err := t.Write(m.path); err != nil {
			return fmt.Errorf("%s: %w", m.path, err)
		}
	}
	if err := setMigratedKeysSince(root); err != nil {
		return err
	}
	resetKeyScanCache()
	if p.keysOnly {
		return nil
	}

	// phase B. Ignore lines and the switch first, so the index is never a
	// commit candidate; then the index, so every number answers before,
	// during and after its file is renamed.
	if _, err := ensureLocalStateIgnored(root); err != nil {
		return err
	}
	if err := setLocalNumbers(root); err != nil {
		return err
	}
	resetIndexCache()
	ix := scopeIndex(root)
	for id, key := range p.keyOf {
		if holder, used := ix.byNum[id]; used && holder != key {
			return fmt.Errorf("number %d is already given to %s in this checkout", id, holder)
		}
		if n, known := ix.byKey[key]; known && n != id {
			return fmt.Errorf("task %s already has number %d in this checkout, not its legacy number %d", key, n, id)
		}
		ix.add(id, key)
	}
	if err := writeIndexFile(root, ix); err != nil {
		return err
	}
	resetIndexCache()

	done := 0
	for _, m := range p.moves {
		if !m.rename && !m.strip {
			continue
		}
		if migrationStopAfter >= 0 && done >= migrationStopAfter {
			return fmt.Errorf("interrupted after %d file(s)", done)
		}
		done++
		if m.rename {
			if err := os.Rename(m.path, m.newPath); err != nil {
				return fmt.Errorf("failed to move %s: %w", m.path, err)
			}
		}
		t, err := task.Parse(m.newPath)
		if err != nil {
			return err
		}
		t.LocalNumber = true // Write then leaves the id line out
		if deps := p.repoint[m.path]; len(deps) > 0 {
			repointDeps(t, deps, p.keyOf)
		}
		repointFrom(t, p.keyOf)
		if err := t.Write(m.newPath); err != nil {
			return fmt.Errorf("moved to %s but failed to rewrite it: %w", m.newPath, err)
		}
	}
	// dependents that were not themselves migrated on this run
	moved := map[string]bool{}
	for _, m := range p.moves {
		if m.rename || m.strip {
			moved[m.path] = true
		}
	}
	for path, deps := range p.repoint {
		if moved[path] {
			continue
		}
		t, err := task.Parse(path)
		if err != nil {
			return err
		}
		repointDeps(t, deps, p.keyOf)
		if err := t.Write(path); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	resetKeyScanCache()
	resetIndexCache()
	return nil
}

// repointFrom rewrites a from: that holds a shared number to the key that
// number now has. Left as a number it would be read through legacy_id, and
// name another ticket the day two tickets claim one legacy number.
func repointFrom(t *task.Task, keyOf map[int]string) {
	n, err := strconv.Atoi(strings.TrimSpace(t.From))
	if err != nil {
		return
	}
	if key, ok := keyOf[n]; ok {
		t.From = key
	}
}

// repointDeps moves the named numbers from depends_on to depends_on_keys.
func repointDeps(t *task.Task, deps []int, keyOf map[int]string) {
	move := map[int]bool{}
	for _, d := range deps {
		move[d] = true
	}
	have := map[string]bool{}
	for _, k := range t.DependsOnKeys {
		have[strings.ToLower(k)] = true
	}
	kept := t.DependsOn[:0:0]
	for _, n := range t.DependsOn {
		if !move[n] {
			kept = append(kept, n)
			continue
		}
		if key := keyOf[n]; !have[key] {
			have[key] = true
			t.DependsOnKeys = append(t.DependsOnKeys, key)
		}
	}
	t.DependsOn = kept
}

// runKeyMigration is `pin keys --plan` and `pin keys --apply`.
func runKeyMigration(root string, apply, keysOnly bool) error {
	run := func() error {
		plan, err := planKeyMigration(root, keysOnly)
		if err != nil {
			return err
		}
		lines := plan.manifest()
		if len(lines) == 0 {
			fmt.Println("Nothing to migrate: every task in this scope already has its key and legacy number in place.")
			if !keysOnly && apply && !localNumbersOn(root) {
				// an empty scope still makes the switch
				if _, err := ensureLocalStateIgnored(root); err != nil {
					return err
				}
				return setLocalNumbers(root)
			}
			return nil
		}
		for _, line := range append(lines, plan.settingsNotes()...) {
			fmt.Println(line)
		}
		what := "renamed to key names"
		if keysOnly {
			what = "given a key and legacy_id, file names unchanged"
		}
		if !apply {
			fmt.Printf("Plan: %d task(s) to be %s. Nothing changed; run `pin keys --apply` to do exactly this.\n", len(plan.moves), what)
			return nil
		}
		if err := applyKeyMigration(plan); err != nil {
			return fmt.Errorf("%w\nThe migration stopped part way. Nothing is lost: run `pin keys --apply` again to finish it", err)
		}
		fmt.Printf("Migrated: %d task(s) %s.\n", len(plan.moves), what)
		if keysOnly {
			fmt.Println("Old numbers work as before. Run `pin keys --apply` once every host that writes this scope runs pin 1.4.0 or later.")
		} else {
			fmt.Println("Old numbers still answer in this checkout, and in any other once it has pulled: they are seeded from legacy_id.")
			fmt.Println("Quote keys, not numbers, in commits and shared text. Run `pin doctor` to confirm the scope is clean.")
			fmt.Printf("Every pin that writes this scope must now be %s or later: an older one shows these tasks as number 0.\n", collabMinPin)
		}
		return nil
	}
	if !apply {
		return run()
	}
	return withProjectWriteLock(root, run)
}
