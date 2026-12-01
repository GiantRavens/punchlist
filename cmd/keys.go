package cmd

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// A key is a task's shared identity (pin #56): six characters of lowercase
// RFC 4648 base32, the first always a letter. Minting needs no counter, lock
// or network, so two contributors who cannot see each other do not collide
// the way they do on the next integer.
//
// The leading letter is what keeps a key, and any prefix of one, from ever
// reading as a number: "23" is always task 23, never the start of a key.
const (
	keyAlphabet  = "abcdefghijklmnopqrstuvwxyz234567"
	keyLetters   = 26 // the first keyLetters characters of keyAlphabet
	keyLength    = 6
	keyMinPrefix = 4 // shortest prefix accepted as a reference
)

// errAmbiguousKey marks a prefix that matches more than one task. Callers
// that fall back to "treat the words as a title" must not do so for this.
var errAmbiguousKey = errors.New("ambiguous key prefix")

// keyedTask is one task's identity pair, read from its frontmatter.
type keyedTask struct {
	Key     string
	ID      int // the shared number in the file; 0 for a task named by key
	Path    string
	Created string // created_at as written, for ordering new arrivals
	Legacy  int    // legacy_id: the shared number it had before migration
}

// isKeyShaped reports whether token could be a key or a prefix of one. It
// says nothing about whether such a key exists.
func isKeyShaped(token string) bool {
	if len(token) < keyMinPrefix {
		return false
	}
	if token[0] < 'a' || token[0] > 'z' {
		return false
	}
	for i := 0; i < len(token); i++ {
		if !strings.ContainsRune(keyAlphabet, rune(token[i])) {
			return false
		}
	}
	return true
}

// newKey draws one random key.
func newKey() (string, error) {
	buf := make([]byte, keyLength)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("could not draw a random key: %w", err)
	}
	out := make([]byte, keyLength)
	// 26 does not divide 256, so reduce the first byte without bias
	for {
		if int(buf[0]) < 256-(256%keyLetters) {
			break
		}
		if _, err := rand.Read(buf[:1]); err != nil {
			return "", fmt.Errorf("could not draw a random key: %w", err)
		}
	}
	out[0] = keyAlphabet[int(buf[0])%keyLetters]
	for i := 1; i < keyLength; i++ {
		out[i] = keyAlphabet[int(buf[i])%len(keyAlphabet)] // 32 divides 256
	}
	return string(out), nil
}

// mintKey draws a key that no task on disk already holds, trash included (a
// deleted task keeps its key the way it keeps its id). It also refuses a key
// that is a prefix of an existing one or has an existing one as its prefix,
// so a full key is never an ambiguous reference. Call under the write lock.
func mintKey(tasksPath string) (string, error) {
	existing := scanKeys(tasksPath)
	if trash, err := trashDir(); err == nil {
		existing = append(existing, scanKeys(trash)...)
	}
	for attempt := 0; attempt < 64; attempt++ {
		key, err := newKey()
		if err != nil {
			return "", err
		}
		clash := false
		for _, kt := range existing {
			if strings.HasPrefix(kt.Key, key) || strings.HasPrefix(key, kt.Key) {
				clash = true
				break
			}
		}
		if !clash {
			return key, nil
		}
	}
	return "", fmt.Errorf("could not mint a free key after 64 draws")
}

// scanKeys reads the key and id of every task under dir. It reads only each
// file's frontmatter, not the body, so it stays cheap on a large scope.
// Tasks without a key are left out.
func scanKeys(dir string) []keyedTask {
	var out []keyedTask
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".md") {
			return nil
		}
		// a key that is not one pin writes is no key: it must not reach the
		// number index, a file name or a lookup (doctor reports invalid_key)
		if key, id, created, ok := readIdentity(path); ok && validKey(key) {
			out = append(out, keyedTask{Key: key, ID: id, Path: path, Created: created, Legacy: readLegacyID(path)})
		}
		return nil
	})
	return out
}

// readIdentity pulls the top-level key:, id: and created_at: values out of a
// task file's frontmatter. ok is false when the file has no frontmatter, or
// neither an id nor a key.
func readIdentity(path string) (key string, id int, created string, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, "", false
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	if !sc.Scan() || sc.Text() != "---" {
		return "", 0, "", false
	}
	hasID := false
	for sc.Scan() {
		line := sc.Text()
		if line == "---" {
			break
		}
		if v, found := strings.CutPrefix(line, "key:"); found {
			key = strings.ToLower(strings.Trim(strings.TrimSpace(v), `"'`))
		} else if v, found := strings.CutPrefix(line, "id:"); found {
			if n, convErr := strconv.Atoi(strings.TrimSpace(v)); convErr == nil {
				id, hasID = n, true
			}
		} else if v, found := strings.CutPrefix(line, "created_at:"); found {
			created = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return key, id, created, hasID || key != ""
}

// readLegacyID pulls legacy_id out of a task file's frontmatter, 0 if none.
func readLegacyID(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	if !sc.Scan() || sc.Text() != "---" {
		return 0
	}
	for sc.Scan() {
		line := sc.Text()
		if line == "---" {
			break
		}
		if v, found := strings.CutPrefix(line, "legacy_id:"); found {
			n, _ := strconv.Atoi(strings.TrimSpace(v))
			return n
		}
	}
	return 0
}

// legacyKey derives the key of a task that existed before its scope had
// keys (pin #59). It is a function of the task's number and creation time,
// not a random draw, so two checkouts that migrate the same scope apart
// (two branches, two machines) give every task the same key and the same
// file name, and their work merges. salt is raised only when the key is
// already taken.
//
// created is created_at as written in the file, reduced to an instant so
// that respelling it changes nothing (Z for +00:00, a T for a space). A
// timestamp with no zone is taken as UTC here, whatever zone the machine is
// in: a key must not depend on where it was derived, and UTC is what an
// older pin makes of such a value when it rewrites the file, so the key
// comes back the same after that too. Text that is no timestamp at all is
// used as it stands.
func legacyKey(id int, created string, salt int) string {
	stamp := strings.Trim(strings.TrimSpace(created), `"'`)
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999", "2006-01-02"} {
		if t, err := time.Parse(layout, stamp); err == nil {
			stamp = strconv.FormatInt(t.UTC().UnixNano(), 10)
			break
		}
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("pin-legacy\x00%d\x00%s\x00%d", id, stamp, salt)))
	out := make([]byte, keyLength)
	out[0] = keyAlphabet[int(sum[0])%keyLetters]
	for i := 1; i < keyLength; i++ {
		out[i] = keyAlphabet[int(sum[i])%len(keyAlphabet)]
	}
	return string(out)
}

// sameLegacyTask reports whether the numbered file at path is the task that
// key names: it holds that key, or it holds none and the key is the one its
// number and creation time derive. The second case is a migrated task whose
// file went back to its old name and content (a `git checkout` of a commit
// from before the migration) while this checkout's index kept the number.
func sameLegacyTask(path, key string) bool {
	own, id, created, ok := readIdentity(path)
	if !ok || key == "" {
		return false
	}
	if own != "" {
		return own == key
	}
	for salt := 0; salt < 4; salt++ {
		if legacyKey(id, created, salt) == key {
			return true
		}
	}
	return false
}

// keyScanCache holds one scan of the scope's keys for the life of a command.
// Deciding whether free-form words are references or a title asks about
// every word, and a walk per word made a ten-word create take over a second
// on a 4,000-task scope. Reset per command (NewRootCmd); mintKey never uses
// it, because a mint must see the disk as it is under the lock.
var keyScanCache = map[string][]keyedTask{}

func resetKeyScanCache() {
	keyScanCache = map[string][]keyedTask{}
	resetIndexCache()
}

func cachedKeys(tasksPath string) []keyedTask {
	if kts, ok := keyScanCache[tasksPath]; ok {
		return kts
	}
	kts := scanKeys(tasksPath)
	keyScanCache[tasksPath] = kts
	return kts
}

// keyMatches finds the tasks whose key is exactly token and the tasks whose
// keys merely start with it. More than one exact match means a duplicated
// key (two clones drew the same one, or a file was copied); callers must
// refuse it, not take the first. Both are empty for a token that is not
// key-shaped or when no scope is found.
func keyMatches(token string) (exact, prefixHits []keyedTask) {
	if !isKeyShaped(token) {
		return nil, nil
	}
	tasksPath, err := tasksDir()
	if err != nil {
		return nil, nil
	}
	for _, kt := range cachedKeys(tasksPath) {
		switch {
		case kt.Key == token:
			exact = append(exact, kt)
		case strings.HasPrefix(kt.Key, token):
			prefixHits = append(prefixHits, kt)
		}
	}
	return exact, prefixHits
}

func describeKeyed(kts []keyedTask) string {
	names := make([]string, 0, len(kts))
	for _, m := range kts {
		names = append(names, fmt.Sprintf("%s (#%d, %s)", m.Key, m.ID, filepath.Base(m.Path)))
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// resolveKeyToken resolves a non-numeric reference. allowPrefix says whether
// a unique prefix may stand for the key.
func resolveKeyToken(token string, allowPrefix bool) (int, error) {
	lowered := strings.ToLower(token)
	exact, prefixHits := keyMatches(lowered)
	switch {
	case len(exact) == 1:
		return numberOfKeyed(exact[0])
	case len(exact) > 1:
		if root, err := punchlistRoot(); err == nil && len(exact) == 2 {
			if private, ok := privateTwin(root, []string{exact[0].Path, exact[1].Path}); ok {
				for _, kt := range exact {
					if kt.Path == private {
						return numberOfKeyed(kt)
					}
				}
			}
		}
		return 0, fmt.Errorf("%w: key %q is held by %d tasks: %s; `pin doctor` reports duplicate_key, and the task that arrived later must take a new key", errAmbiguousKey, token, len(exact), describeKeyed(exact))
	case len(prefixHits) == 0:
		return 0, fmt.Errorf("invalid task ID: %s", token)
	case !allowPrefix:
		return 0, fmt.Errorf("%w: %q matches %s; this command needs the full key or the number", errKeyPrefix, token, describeKeyed(prefixHits))
	case len(prefixHits) == 1:
		return numberOfKeyed(prefixHits[0])
	default:
		return 0, fmt.Errorf("%w %q matches %d tasks: %s", errAmbiguousKey, token, len(prefixHits), describeKeyed(prefixHits))
	}
}

// numberOfKeyed gives the number this checkout uses for a task found by key:
// the shared one in its file, or its local one from the index.
func numberOfKeyed(kt keyedTask) (int, error) {
	if kt.ID != 0 {
		return kt.ID, nil
	}
	root, err := punchlistRoot()
	if err != nil {
		return 0, err
	}
	if n := scopeIndex(root).byKey[kt.Key]; n > 0 {
		return n, nil
	}
	return 0, fmt.Errorf("task %s has no number in this checkout yet; run `pin ls` once, then retry", kt.Key)
}

// resolveTaskRef turns one reference typed by a person or an agent into the
// task's local number. It accepts a number, a full key, or an unambiguous
// key prefix of at least keyMinPrefix characters. A prefix matching several
// tasks, or a key held by several, is an error wrapping errAmbiguousKey;
// nothing is guessed.
//
// The result is a number because every command still finds its file by
// number. After a merge two tasks can hold one number, and then the key
// resolves but the lookup refuses as ambiguous until `pin renumber
// --collisions` (which keeps keys) is run. Numbers leave the shared files in
// pin #58, which removes that case.
func resolveTaskRef(token string) (int, error) {
	token = strings.TrimSpace(token)
	if n, err := strconv.Atoi(token); err == nil {
		return n, nil
	}
	return resolveKeyToken(token, true)
}

// errKeyPrefix marks a key prefix given where a full key is required.
var errKeyPrefix = errors.New("key prefix where a full key is required")

// resolveTaskRefExact is resolveTaskRef for commands whose arguments may also
// be plain words: the state commands (which create a task from a title) and
// pin tag (ids followed by tag words). There a short prefix could be an
// ordinary word, so only a number or a full key is a reference. A prefix that
// does match a task is refused with the full key named, never guessed.
func resolveTaskRefExact(token string) (int, error) {
	token = strings.TrimSpace(token)
	if n, err := strconv.Atoi(token); err == nil {
		return n, nil
	}
	return resolveKeyToken(token, false)
}

// isExactKey reports whether token is the full key of a task in this scope
// (a duplicated key counts: the caller's resolution then refuses it loudly).
func isExactKey(token string) bool {
	exact, _ := keyMatches(strings.ToLower(strings.TrimSpace(token)))
	return len(exact) > 0
}

// isKeyPrefixHit reports whether token is a proper prefix of some task's key.
func isKeyPrefixHit(token string) bool {
	exact, hits := keyMatches(strings.ToLower(strings.TrimSpace(token)))
	return len(exact) == 0 && len(hits) > 0
}

// ---------------------------------------------------------------------------
// Actor: who made a change
// ---------------------------------------------------------------------------

// logActorPattern finds the actor suffix on a log line. The actor trails the
// message so the "- <timestamp>: " head of the line, which the MCP server,
// the bridge and older pins all parse, is unchanged.
var logActorPattern = regexp.MustCompile(` \[by ([^\]\s]+)\]$`)

// currentActor names whoever is running this command: PIN_ACTOR if set,
// otherwise user@host, with an agent: prefix when an agent harness is
// detected. The host is the short hostname.
func currentActor() string {
	if v := sanitizeActor(os.Getenv("PIN_ACTOR")); v != "" {
		return v
	}
	name := "unknown"
	if u, err := user.Current(); err == nil && u.Username != "" {
		name = u.Username
	}
	if os.Getenv("CLAUDECODE") != "" {
		name = "agent:claude"
	}
	host := "localhost"
	if h, err := os.Hostname(); err == nil && h != "" {
		host = strings.ToLower(strings.SplitN(h, ".", 2)[0])
	}
	return sanitizeActor(name + "@" + host)
}

// sanitizeActor keeps an actor to one token that cannot break the suffix.
func sanitizeActor(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == ']' || r == '[' || r == '(' || r == ')' || r == ' ' || r == '\t' || r == '\n' || r == '\r':
			b.WriteRune('-')
		case r < 0x20 || r == 0x7f:
			// a control character (an escape sequence) has no place in a name
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// formatLogEntry builds one ## Log line.
func formatLogEntry(at time.Time, message, actor string) string {
	line := fmt.Sprintf("- %s: %s", at.UTC().Format(time.RFC3339), message)
	if actor != "" {
		line += " [by " + actor + "]"
	}
	return line
}

// logLineActor returns the actor recorded on a log line and the line without
// it. Lines written before actors existed return an empty actor.
func logLineActor(line string) (actor, rest string) {
	m := logActorPattern.FindStringSubmatchIndex(line)
	if m == nil {
		return "", line
	}
	return line[m[2]:m[3]], line[:m[0]]
}
