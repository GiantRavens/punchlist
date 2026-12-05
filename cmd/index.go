package cmd

import (
	"bufio"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"punchlist/task"
)

// The local index (pin #58). In a scope with local numbers a new task's file
// is named <key>-<slug>.md and holds no number. The number a person types is
// this checkout's own, kept in .punchlist/local/index as "number key" lines.
// Two clones that cannot see each other therefore never collide on a number:
// each numbers what it sees, in the order it sees it, and the shared files
// name tasks by key only.
//
// Rules the index keeps:
//   - a number, once given, never changes and is never reused, even after its
//     task is deleted (the entry stays as a tombstone);
//   - numbers start above every number already in use here, shared ones
//     (NNN-slug.md files, trash included) as well as local ones;
//   - the file is never committed (.punchlist/local/ is git-ignored). One
//     person's machines may carry it between them with a file syncer; a
//     conflict copy the syncer leaves is merged, never discarded.

const indexFileName = "index"

type localIndex struct {
	byNum map[int]string
	byKey map[string]int
	max   int
}

func newLocalIndex() *localIndex {
	return &localIndex{byNum: map[int]string{}, byKey: map[string]int{}}
}

func (ix *localIndex) add(n int, key string) {
	ix.byNum[n] = key
	ix.byKey[key] = n
	if n > ix.max {
		ix.max = n
	}
}

func localStateDir(root string) string {
	return filepath.Join(root, ".punchlist", localDirName)
}

func indexPath(root string) string {
	return filepath.Join(localStateDir(root), indexFileName)
}

// localNumbersOn reports whether new tasks in this scope are named by key
// and numbered locally.
func localNumbersOn(root string) bool {
	c, err := loadCollab(root)
	return err == nil && c.LocalNumbers
}

// indexEntry is one "number key" line.
type indexEntry struct {
	n   int
	key string
}

// readIndexEntries parses an index file. Lines that are not "number key" are
// skipped: the file is plain text a person may have looked at.
func readIndexEntries(path string) ([]indexEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	var entries []indexEntry
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) != 2 {
			continue
		}
		n, convErr := strconv.Atoi(fields[0])
		key := strings.ToLower(fields[1])
		if convErr != nil || n <= 0 || !isKeyShaped(key) {
			continue
		}
		entries = append(entries, indexEntry{n: n, key: key})
	}
	return entries, sc.Err()
}

func writeIndexFile(root string, ix *localIndex) error {
	if err := os.MkdirAll(localStateDir(root), 0755); err != nil {
		return err
	}
	nums := make([]int, 0, len(ix.byNum))
	for n := range ix.byNum {
		nums = append(nums, n)
	}
	sort.Ints(nums)
	var b strings.Builder
	for _, n := range nums {
		fmt.Fprintf(&b, "%d %s\n", n, ix.byNum[n])
	}
	tmp := indexPath(root) + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0644); err != nil {
		return err
	}
	return os.Rename(tmp, indexPath(root))
}

// indexCache holds each scope's index for the life of one command.
var indexCache = map[string]*localIndex{}

func resetIndexCache() {
	indexCache = map[string]*localIndex{}
}

// indexInUse reports whether this scope has, or should have, an index. A
// scope that never turned local numbers on and has no index file is spared
// every bit of this work.
func indexInUse(root string) bool {
	if _, err := os.Stat(indexPath(root)); err == nil {
		return true
	}
	return localNumbersOn(root)
}

// unnumbered lists the tasks on disk that hold a key and no number, the
// trash included, oldest first. These are tasks named by key: this
// checkout's own, or ones that arrived by a pull.
func unnumbered(root string, ix *localIndex) []keyedTask {
	// Fast path: file names alone usually settle it. If every task file is
	// either numbered (NNN-...) or led by a key the index already holds,
	// nothing is waiting, and no file needs opening. Only an unfamiliar
	// name (a new arrival, or a file renamed by hand) forces the full read.
	if !anyUnfamiliarName(root, ix) {
		return nil
	}
	var out []keyedTask
	seen := map[string]bool{}
	for _, dir := range []string{filepath.Join(root, "tasks"), filepath.Join(root, ".trash")} {
		for _, kt := range scanKeys(dir) {
			if kt.ID != 0 || seen[kt.Key] {
				continue
			}
			if _, known := ix.byKey[kt.Key]; known {
				continue
			}
			seen[kt.Key] = true
			out = append(out, kt)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		ti, oki := parseCreated(out[i].Created)
		tj, okj := parseCreated(out[j].Created)
		switch {
		case oki && okj && !ti.Equal(tj):
			return ti.Before(tj)
		case !(oki && okj) && out[i].Created != out[j].Created:
			return out[i].Created < out[j].Created
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// parseCreated reads a created_at as written. Timestamps carry zone offsets,
// so they must be compared as times: as strings, two hosts in different
// zones order wrongly.
func parseCreated(s string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// anyUnfamiliarName reports a task file, trash included, whose name is led
// by neither a number nor a key the index holds.
func anyUnfamiliarName(root string, ix *localIndex) bool {
	found := false
	for _, dir := range []string{filepath.Join(root, "tasks"), filepath.Join(root, ".trash")} {
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".md") {
				return nil
			}
			if leadingTaskID(d.Name()) > 0 {
				return nil
			}
			head := strings.ToLower(strings.SplitN(d.Name(), "-", 2)[0])
			if _, known := ix.byKey[head]; !known {
				found = true
				return filepath.SkipAll
			}
			return nil
		})
		if found {
			return true
		}
	}
	return false
}

// conflictCopies finds copies of the index a file syncer left when two
// machines both added to it while apart.
func conflictCopies(root string) []string {
	matches, _ := filepath.Glob(filepath.Join(localStateDir(root), indexFileName+"*sync-conflict*"))
	sort.Strings(matches)
	return matches
}

// scopeIndex returns the scope's index, brought up to date: conflict copies
// merged in and every key-named task given a number. It returns an empty
// index for a scope that does not use one.
func scopeIndex(root string) *localIndex {
	if ix, ok := indexCache[root]; ok {
		return ix
	}
	ix := newLocalIndex()
	if !indexInUse(root) {
		indexCache[root] = ix
		return ix
	}
	load := func() {
		ix = newLocalIndex()
		entries, err := readIndexEntries(indexPath(root))
		if err != nil {
			fmt.Fprintf(os.Stderr, "Warning: cannot read %s: %v\n", indexPath(root), err)
		}
		for _, e := range entries {
			if _, taken := ix.byNum[e.n]; taken {
				continue // a hand-damaged file: the first claim on a number stands
			}
			if _, known := ix.byKey[e.key]; known {
				continue
			}
			ix.add(e.n, e.key)
		}
	}
	load()

	copies := conflictCopies(root)
	if len(copies) == 0 && len(unnumbered(root, ix)) == 0 {
		indexCache[root] = ix
		return ix
	}

	// There is something to record. Writing needs the scope's lock; a reader
	// (pin ls after a pull) takes it only for this moment.
	_, statErr := os.Stat(indexPath(root))
	hadIndex := statErr == nil
	update := func() error {
		load() // another pin may have written while we waited
		var homeless []string
		for _, path := range copies {
			entries, err := readIndexEntries(path)
			if err != nil {
				return err
			}
			for _, e := range entries {
				if _, known := ix.byKey[e.key]; known {
					continue
				}
				if _, taken := ix.byNum[e.n]; taken {
					// both machines gave out this number; ours stands and
					// the other task takes a new one below
					homeless = append(homeless, e.key)
					continue
				}
				ix.add(e.n, e.key)
			}
		}
		next := ix.max
		if floor := maxOnDiskID(filepath.Join(root, "tasks")); floor > next {
			next = floor
		}
		for _, key := range homeless {
			if _, known := ix.byKey[key]; known {
				continue
			}
			next++
			ix.add(next, key)
		}
		arrivals := unnumbered(root, ix)
		kept := numberArrivals(root, ix, arrivals, next)
		if err := writeIndexFile(root, ix); err != nil {
			return err
		}
		if !hadIndex && len(copies) == 0 && len(arrivals) > kept {
			// A fresh clone, or an index that was deleted (git clean -x
			// removes it). The two cannot be told apart, so say what was
			// done: if there were numbers here before, they may differ now.
			fmt.Fprintf(os.Stderr, "Note: this checkout had no local number index; numbered %d task(s) by age. "+
				"If numbers were in use here before, they may have changed: check with `pin ls` before acting on a number from memory.\n", len(arrivals)-kept)
		}
		for _, path := range copies {
			_ = os.Remove(path)
		}
		if len(homeless) > 0 {
			fmt.Fprintf(os.Stderr, "Note: two machines gave the same number to different tasks while apart; %d task(s) took a new number here.\n", len(homeless))
		}
		return nil
	}
	if err := withProjectWriteLock(root, update); err != nil {
		// Could not record them (the scope is busy, or needs a newer pin).
		// Number them for this run only, so the command still reads right;
		// the next command records them for good.
		next := ix.max
		if floor := maxOnDiskID(filepath.Join(root, "tasks")); floor > next {
			next = floor
		}
		numberArrivals(root, ix, unnumbered(root, ix), next)
		fmt.Fprintf(os.Stderr, "Warning: could not update the local number index (%v); numbers for new arrivals are provisional in this run.\n", err)
	}
	indexCache[root] = ix
	return ix
}

// numberArrivals gives every arrival a number in ix. A task that carries a
// legacy_id (pin #59) takes that number when it is free here, so the number
// people and old commits already use for it holds in every checkout. When
// two arrivals claim one legacy number the older keeps it. Everything else is numbered above floor, in
// the order given (oldest first). It returns how many kept a legacy number.
func numberArrivals(root string, ix *localIndex, arrivals []keyedTask, floor int) (kept int) {
	claims := map[int][]keyedTask{}
	for _, kt := range arrivals {
		if kt.Legacy > 0 {
			claims[kt.Legacy] = append(claims[kt.Legacy], kt)
		}
	}
	seated := map[string]bool{}
	for n, group := range claims {
		if _, taken := ix.byNum[n]; taken {
			continue
		}
		// the rule doctor states (legacyKeeper): the oldest, then the lower
		// key, which is the order arrivals come in
		winner := group[0]
		ix.add(n, winner.Key)
		seated[winner.Key] = true
		kept++
	}
	next := ix.max
	if floor > next {
		next = floor
	}
	for _, kt := range arrivals {
		if seated[kt.Key] {
			continue
		}
		next++
		ix.add(next, kt.Key)
	}
	return kept
}

// nextLocalNumber is the number the next task created here will take.
func nextLocalNumber(root string) int {
	next := scopeIndex(root).max
	if floor := maxOnDiskID(filepath.Join(root, "tasks")); floor > next {
		next = floor
	}
	return next + 1
}

// recordLocalNumber adds one entry to the index on disk and in memory. Call
// under the write lock. It reads the file afresh and refuses a number that is
// already given to another task, whatever this process remembered.
func recordLocalNumber(root string, n int, key string) error {
	entries, err := readIndexEntries(indexPath(root))
	if err != nil {
		return err
	}
	fresh := newLocalIndex()
	for _, e := range entries {
		if _, taken := fresh.byNum[e.n]; taken {
			continue
		}
		if _, known := fresh.byKey[e.key]; known {
			continue
		}
		fresh.add(e.n, e.key)
	}
	if holder, taken := fresh.byNum[n]; taken && holder != key {
		return fmt.Errorf("number %d is already given to %s in %s", n, holder, indexPath(root))
	}
	fresh.add(n, key)
	if err := writeIndexFile(root, fresh); err != nil {
		return err
	}
	indexCache[root] = fresh
	return nil
}

// numberForKey gives the number this checkout uses for the task with the
// given key: the shared number in its file if it has one, else the local
// one. 0 means no task with that key is known here.
func numberForKey(root, key string) int {
	key = strings.ToLower(strings.TrimSpace(key))
	for _, kt := range cachedKeys(filepath.Join(root, "tasks")) {
		if kt.Key == key && kt.ID != 0 {
			return kt.ID
		}
	}
	return scopeIndex(root).byKey[key]
}

// hydrate fills in what a task's file leaves to the checkout: its local
// number, and its dependencies as numbers.
func hydrate(root string, t *task.Task) {
	if t.LocalNumber {
		t.ID = scopeIndex(root).byKey[strings.ToLower(t.Key)] // 0 only if it could not be numbered
	}
	t.DepNumbers = append([]int(nil), t.DependsOn...)
	for _, key := range t.DependsOnKeys {
		n := numberForKey(root, key)
		if n == 0 {
			n = -1 // a key that names no task here: never ready, and doctor says so
		}
		t.DepNumbers = append(t.DepNumbers, n)
	}
}

// loadTask is task.Parse for the CLI: the same file, plus the number and
// dependency numbers this checkout gives it.
func loadTask(path string) (*task.Task, error) {
	t, err := task.Parse(path)
	if err != nil {
		return nil, err
	}
	if root, rootErr := punchlistRoot(); rootErr == nil {
		hydrate(root, t)
	}
	return t, nil
}

// fileForLocalNumber finds the file of the task a local number names. ok is
// false when the number is not a local one (the caller then looks for a
// shared NNN-slug.md file).
func fileForLocalNumber(root string, id int) (path string, ok bool, err error) {
	if !indexInUse(root) {
		return "", false, nil
	}
	key, known := scopeIndex(root).byNum[id]
	if !known {
		return "", false, nil
	}
	var matches []string
	tasksPath := filepath.Join(root, "tasks")
	_ = filepath.WalkDir(tasksPath, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".md") {
			return nil
		}
		if strings.HasPrefix(strings.ToLower(d.Name()), key+"-") {
			matches = append(matches, p)
		}
		return nil
	})
	if len(matches) == 0 {
		// renamed by hand: fall back to the key inside the file
		for _, kt := range cachedKeys(tasksPath) {
			if kt.Key == key {
				matches = append(matches, kt.Path)
			}
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], true, nil
	case 0:
		return "", true, fmt.Errorf("task %d (%s) is no longer in this scope: %s", id, key, whereDidItGo(root, key))
	default:
		if private, ok := privateTwin(root, matches); ok {
			return private, true, nil
		}
		// a file that merely carries the key in its name (a stray copy that
		// is no ticket, or another ticket's file renamed by hand) is not a
		// second holder: only what says so inside counts
		var holders []string
		for _, m := range matches {
			if k, _, _, ok := readIdentity(m); ok && k == key {
				holders = append(holders, m)
			}
		}
		if len(holders) == 1 {
			return holders[0], true, nil
		}
		return "", true, fmt.Errorf("task %d: key %s is held by %d files: %s; `pin doctor` reports duplicate_key", id, key, len(matches), strings.Join(matches, ", "))
	}
}

// whereDidItGo explains a tombstone: a number whose task has no file.
func whereDidItGo(root, key string) string {
	for _, kt := range scanKeys(filepath.Join(root, ".trash")) {
		if kt.Key == key {
			return "it was deleted here and is in .trash/. The number is kept and will not be reused"
		}
	}
	if _, err := gitTopLevel(root); err == nil {
		out, gitErr := git(root, "log", "-1", "--diff-filter=D", "--format=%h %s", "--",
			"tasks/"+key+"-*", "tasks/"+privateDirName+"/"+key+"-*")
		if gitErr == nil && strings.TrimSpace(out) != "" {
			return "its file was removed in commit " + strings.TrimSpace(out) + ". The number is kept and will not be reused"
		}
	}
	return "its file is gone (removed upstream, or deleted outside pin). The number is kept and will not be reused"
}
