package cmd

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"

	"punchlist/task"
)

// Merging a ticket by its structure (pin #60). Every pin mutation appends to
// ## Log and changes updated_at, so two branches that touch one ticket
// conflict under plain git nearly every time, and a bulk retag conflicts with
// every open branch. A ticket is not prose, though: it is fields, lists and a
// few sections, and each of those has an obvious way to combine.
//
//	Log, Notes       union of the entries, in time order; nothing anyone
//	                 wrote is dropped
//	Acceptance       items matched by text; a tick from either side stands
//	tags, deps,      merged as sets: an add and a remove on different members
//	refs             both stand
//	state, priority, a change on one side stands; a change on both goes to the
//	due, title       side that acted later, and the overruled value is written
//	                 into the log with who set it
//	prose sections   merged line by line; where both sides rewrote the same
//	                 lines, git's markers stay in that section only
//
// mergeTicket is the one function. It is reached two ways: as a git merge
// driver (`pin merge-file`, set up by `pin hooks install`) and as
// `pin resolve`, which rebuilds an already-conflicted ticket from the three
// versions git keeps in its index. A fresh clone has no driver, so the second
// is what makes this work without setup.
//
// Two rules keep it honest. A part neither side changed, or only one side
// changed, is carried over byte for byte: the structural merge runs only on a
// part both sides changed. And a file that is not a well-formed ticket (no
// frontmatter, frontmatter only the fallback reader can parse, CRLF line
// ends) is refused, so the caller hands it to git's own merge: every .md
// under tasks/ is routed here, and not every one of them is a ticket.
//
// The result does not depend on which side is "ours" or on when the merge is
// run: the two sides are put in a fixed order first, so the same three
// versions give the same bytes in every checkout.

// mergeResult is what a merge produced.
type mergeResult struct {
	Text      []byte
	Conflicts []string // headings of sections that still hold conflict markers
	Overruled []string // field clashes settled by time, as written into the log
}

var (
	entryStamp   = regexp.MustCompile(`^- (\d{4}-\d{2}-\d{2}T[0-9:.]+(?:Z|[+-]\d{2}:\d{2})): `)
	checkboxLine = regexp.MustCompile(`^- \[([ xX])\] (.*)$`)
	// mergeClashLine is how an overruled field is recorded. Doctor reads it.
	mergeClashLine = regexp.MustCompile(`: Merge: (state|priority|due|title|assignee) (.+?) (?:\(set by [^)]*\) )?overruled by (.+?) \[by merge\]$`)
	// mergeBothClaimed records two claims made apart by what reads as the
	// same person: two agents on one machine have one name between them.
	mergeBothClaimed = regexp.MustCompile(`: Merge: both sides claimed this ticket as (.+?) \[by merge\]$`)
	// mergeConfirmNote is what `pin resolve --confirm` writes.
	mergeConfirmNote = "Merge clash confirmed"
)

// mergeSection is one "## Heading" block of a ticket body.
type mergeSection struct {
	heading string // "## Log"; "" for the text before the first heading
	key     string // heading plus its occurrence, so a repeated heading is not folded into the first
	text    string // everything after the heading line, outer blank lines trimmed
}

// fenceLine reports a line that opens or closes a fenced code block.
func fenceLine(line string) bool {
	t := strings.TrimSpace(line)
	return strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~")
}

// splitBody cuts a body into the text before its first section and its
// sections, in order. A "## " line inside a fenced code block is text.
func splitBody(body string) []mergeSection {
	return splitBodyFenced(body, balancedFences(body))
}

// balancedFences reports whether every fenced code block in text is closed.
// One left open would swallow every heading and entry after it, so a text
// with an odd number of fence lines is read as if it had none.
func balancedFences(text string) bool {
	n := 0
	for _, line := range strings.Split(text, "\n") {
		if fenceLine(line) {
			n++
		}
	}
	return n%2 == 0
}

func splitBodyFenced(body string, fences bool) []mergeSection {
	sections := []mergeSection{{}}
	seen := map[string]int{}
	var cur []string
	flush := func() {
		sections[len(sections)-1].text = strings.Trim(strings.Join(cur, "\n"), "\n")
		cur = nil
	}
	inFence := false
	for _, line := range strings.Split(body, "\n") {
		if fences && fenceLine(line) {
			inFence = !inFence
		}
		if !inFence && strings.HasPrefix(line, "## ") {
			flush()
			heading := strings.TrimRight(line, " ")
			seen[heading]++
			sections = append(sections, mergeSection{heading: heading, key: fmt.Sprintf("%s\x00%d", heading, seen[heading])})
			continue
		}
		cur = append(cur, line)
	}
	flush()
	return sections
}

func sectionByKey(sections []mergeSection, key string) (mergeSection, bool) {
	for _, s := range sections {
		if s.key == key {
			return s, true
		}
	}
	return mergeSection{}, false
}

// render gives a section back as text.
func (s mergeSection) render() string {
	if s.heading == "" {
		return s.text
	}
	return joinBlocks(s.heading, s.text)
}

// listEntry is one item of a list section, with every line that belongs to
// it: a note may run to several paragraphs and hold bullets of its own.
type listEntry struct {
	text string
	at   time.Time // from the entry, or inherited from the one before it
}

// splitEntries separates a list section into the text that leads it and its
// entries. What starts an entry depends on the section: a timestamped line in
// the log and the notes, a checkbox in the acceptance list. Any other line,
// "- " or not, continues the entry above it.
func splitEntries(text string, checkbox bool) (lead string, entries []listEntry) {
	var leadLines []string
	var last time.Time
	fences, inFence := balancedFences(text), false
	for _, line := range strings.Split(text, "\n") {
		if fences && fenceLine(line) {
			inFence = !inFence
		}
		starts := false
		if inFence || (fences && fenceLine(line)) {
			// a log line pasted into a code block is part of the note that
			// quotes it, not an entry of its own
		} else if checkbox {
			starts = checkboxLine.MatchString(line)
		} else if m := entryStamp.FindStringSubmatch(line); m != nil {
			starts = true
			if t, err := time.Parse(time.RFC3339Nano, m[1]); err == nil {
				last = t
			}
		}
		switch {
		case starts:
			entries = append(entries, listEntry{text: line, at: last})
		case len(entries) > 0:
			entries[len(entries)-1].text += "\n" + line
		default:
			leadLines = append(leadLines, line)
		}
	}
	for i := range entries {
		entries[i].text = strings.TrimRight(entries[i].text, "\n ")
	}
	return strings.Trim(strings.Join(leadLines, "\n"), "\n"), entries
}

// entryIdentity is what makes two entries the same one: the whole text of a
// log line or a note, which are never edited once written; for an acceptance
// item its first line without the box, so that ticking it, or ticking a
// sub-item under it, does not make it a different item.
func entryIdentity(e listEntry, checkbox bool) string {
	if checkbox {
		first, _, _ := strings.Cut(e.text, "\n")
		if m := checkboxLine.FindStringSubmatch(first); m != nil {
			return m[2]
		}
	}
	return e.text
}

// entryRest is what follows an entry's first line.
func entryRest(e listEntry) string {
	_, rest, _ := strings.Cut(e.text, "\n")
	return rest
}

func entryChecked(e listEntry) bool {
	m := checkboxLine.FindStringSubmatch(strings.SplitN(e.text, "\n", 2)[0])
	return m != nil && m[1] != " "
}

// keyedEntries gives each entry a key that is its identity plus which
// occurrence it is, so two entries with the same text stay two.
func keyedEntries(list []listEntry, checkbox bool) (keys []string, byKey map[string]listEntry) {
	count := map[string]int{}
	byKey = map[string]listEntry{}
	for _, e := range list {
		id := entryIdentity(e, checkbox)
		count[id]++
		k := fmt.Sprintf("%s\x00%d", id, count[id])
		keys = append(keys, k)
		byKey[k] = e
	}
	return keys, byKey
}

// mergeEntries is a three-way merge of a list as a set of entries: what
// either side added is kept, and what one side removed is gone unless the
// other side changed it (ticked it) in the meantime. byTime orders the result
// by timestamp, keeping each side's own order among entries of one instant;
// otherwise the first side's entries come first and the second's additions
// follow. extra entries are added as if both sides had written them.
func mergeEntries(base, first, second []listEntry, checkbox, byTime bool, extra []listEntry) (merged []listEntry, conflict bool) {
	_, b := keyedEntries(base, checkbox)
	fKeys, f := keyedEntries(first, checkbox)
	sKeys, s := keyedEntries(second, checkbox)

	var out []listEntry
	seen := map[string]bool{}
	add := func(k string) {
		if seen[k] {
			return
		}
		be, inBase := b[k]
		fe, inFirst := f[k]
		se, inSecond := s[k]
		e := fe
		if !inFirst {
			e = se
		}
		if checkbox {
			bc := inBase && entryChecked(be)
			fc, sc := bc, bc
			if inFirst {
				fc = entryChecked(fe)
			}
			if inSecond {
				sc = entryChecked(se)
			}
			// removed on one side: gone, unless the other changed it (its
			// box, a sub-item's box, a line under it), which is work that
			// must not vanish
			if inBase && !inFirst && sc == bc && entryRest(se) == entryRest(be) {
				return
			}
			if inBase && !inSecond && fc == bc && entryRest(fe) == entryRest(be) {
				return
			}
			checked := fc
			if fc == bc {
				checked = sc // only the second side moved it, or nobody did
			}
			head, _, _ := strings.Cut(e.text, "\n")
			m := checkboxLine.FindStringSubmatch(head)
			box := "- [ ] "
			if checked {
				box = "- [x] "
			}
			// the lines under the item (sub-items, detail) are merged as
			// text: each side may have changed a different one
			rest := entryRest(e)
			if inFirst && inSecond {
				var clash bool
				rest, clash = mergeProse(entryRest(be), entryRest(fe), entryRest(se))
				conflict = conflict || clash
			}
			e.text = box + m[2]
			if rest != "" {
				e.text += "\n" + rest
			}
		} else if inBase && (!inFirst || !inSecond) {
			return // one side took it out
		}
		seen[k] = true
		out = append(out, e)
	}
	// When one side already holds everything the other has, its order is
	// the order: merging a result with one of its own parents again must
	// change nothing.
	if containsAll(sKeys, fKeys) && !containsAll(fKeys, sKeys) {
		fKeys, sKeys = sKeys, fKeys
	}
	for _, k := range fKeys {
		add(k)
	}
	for _, k := range sKeys {
		add(k)
	}
	have := map[string]bool{}
	for _, e := range out {
		have[e.text] = true
	}
	for _, e := range extra {
		if !have[e.text] {
			have[e.text] = true
			out = append(out, e)
		}
	}
	if byTime {
		sort.SliceStable(out, func(i, j int) bool { return out[i].at.Before(out[j].at) })
	}
	return out, conflict
}

// containsAll reports whether every member of part is in whole.
func containsAll(whole, part []string) bool {
	have := map[string]bool{}
	for _, v := range whole {
		have[v] = true
	}
	for _, v := range part {
		if !have[v] {
			return false
		}
	}
	return true
}

func sameList(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// mergeProse merges free text line by line with git's own three-way merge.
// Where both sides changed the same lines, the conflict markers are left in
// the text and conflict is true.
func mergeProse(base, first, second string) (merged string, conflict bool) {
	switch {
	case first == second, second == base:
		return first, false
	case first == base:
		return second, false
	}
	dir, err := os.MkdirTemp("", "pin-merge-")
	if err == nil {
		defer os.RemoveAll(dir)
		write := func(name, text string) string {
			p := filepath.Join(dir, name)
			if text != "" && !strings.HasSuffix(text, "\n") {
				text += "\n"
			}
			_ = os.WriteFile(p, []byte(text), 0600)
			return p
		}
		c := exec.Command("git", "merge-file", "-p", "-L", "one side", "-L", "before", "-L", "other side",
			write("a", first), write("base", base), write("b", second))
		var stdout bytes.Buffer
		c.Stdout = &stdout
		runErr := c.Run()
		if runErr == nil {
			return strings.TrimRight(stdout.String(), "\n"), false
		}
		if exit, ok := runErr.(*exec.ExitError); ok && exit.ExitCode() > 0 && exit.ExitCode() < 127 && stdout.Len() > 0 {
			return strings.TrimRight(stdout.String(), "\n"), true
		}
	}
	// no git to ask: the whole text is the conflict
	return "<<<<<<< one side\n" + first + "\n=======\n" + second + "\n>>>>>>> other side", true
}

// mergeSet is a three-way merge of a list used as a set: the first side's
// order, then what the second added; a member either side removed is gone.
func mergeSet(base, first, second []string) []string {
	switch {
	case sameList(first, second), sameList(second, base):
		return first
	case sameList(first, base):
		return second
	}
	if containsAll(second, first) && !containsAll(first, second) {
		first, second = second, first
	}
	has := func(list []string, v string) bool {
		for _, x := range list {
			if x == v {
				return true
			}
		}
		return false
	}
	keep := func(v string) bool {
		return !(has(base, v) && (!has(first, v) || !has(second, v)))
	}
	var out []string
	if containsAll(first, second) {
		// one side holds everything the other has: its order is the order
		for _, v := range first {
			if !has(out, v) && keep(v) {
				out = append(out, v)
			}
		}
		return out
	}
	// each side has something the other lacks: what survives of the base in
	// the base's order, then the additions in sorted order. No side's order
	// is preferred, so the result is the same on any later merge.
	for _, v := range base {
		if !has(out, v) && has(first, v) && has(second, v) {
			out = append(out, v)
		}
	}
	var added []string
	for _, v := range append(append([]string(nil), first...), second...) {
		if !has(base, v) && !has(added, v) {
			added = append(added, v)
		}
	}
	sort.Strings(added)
	return append(out, added...)
}

func mergeIntSet(base, first, second []int) []int {
	str := func(list []int) []string {
		out := make([]string, len(list))
		for i, n := range list {
			out[i] = fmt.Sprint(n)
		}
		return out
	}
	var out []int
	for _, s := range mergeSet(str(base), str(first), str(second)) {
		var n int
		fmt.Sscan(s, &n)
		out = append(out, n)
	}
	return out
}

// mergeMap is a three-way merge of a map, key by key. A key both sides
// changed differently goes to the side that acted later.
func mergeMap(base, first, second map[string]interface{}, firstLater func(f, s string) bool) map[string]interface{} {
	keys := map[string]bool{}
	for k := range first {
		keys[k] = true
	}
	for k := range second {
		keys[k] = true
	}
	out := map[string]interface{}{}
	for k := range keys {
		b, inB := base[k]
		f, inF := first[k]
		s, inS := second[k]
		fSame := inF == inB && reflect.DeepEqual(f, b)
		sSame := inS == inB && reflect.DeepEqual(s, b)
		pickFirst := true
		switch {
		case inF == inS && reflect.DeepEqual(f, s):
		case fSame:
			pickFirst = false
		case sSame:
		default:
			pickFirst = firstLater(fmt.Sprint(f), fmt.Sprint(s))
		}
		if pickFirst && inF {
			out[k] = f
		} else if !pickFirst && inS {
			out[k] = s
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func stampOf(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// logEntriesOf returns a ticket's log entries.
func logEntriesOf(t *task.Task) []listEntry {
	for _, s := range splitBody(t.Body) {
		if s.heading == "## Log" {
			_, entries := splitEntries(s.text, false)
			return entries
		}
	}
	return nil
}

// stateMarkers are the log lines that record a change of state.
var stateMarkers = []string{"state changed from"}

// activity is when a side last did something the base does not hold, and who
// did it: the newest log entry it added whose message starts with one of
// markers, in lower case (the lines pin writes when that field changes:
// "State changed from", "priority changed from", "priority set to", "added
// due date", "due date changed to"). With no such entry, the newest entry
// it added at all; with none of those either, its updated_at.
// markedActivity is activity for one field only: zero when none of the
// side's own lines changed it.
func markedActivity(side *task.Task, baseLog map[string]bool, markers []string) (time.Time, string) {
	var at time.Time
	actor := ""
	for _, e := range logEntriesOf(side) {
		if baseLog[e.text] || e.at.IsZero() {
			continue
		}
		line := strings.SplitN(e.text, "\n", 2)[0]
		if strings.Contains(line, ": Merge: ") {
			continue
		}
		for _, marker := range markers {
			if strings.Contains(strings.ToLower(line), ": "+marker) && !e.at.Before(at) {
				at = e.at
				actor, _ = logLineActor(line)
			}
		}
	}
	return at, actor
}

func activity(side *task.Task, baseLog map[string]bool, markers []string) (time.Time, string) {
	var at, anyAt time.Time
	actor, anyActor := "", ""
	for _, e := range logEntriesOf(side) {
		if baseLog[e.text] || e.at.IsZero() {
			continue
		}
		line := strings.SplitN(e.text, "\n", 2)[0]
		if strings.Contains(line, ": Merge: ") {
			continue // a merge's own record is not somebody acting
		}
		who, _ := logLineActor(line)
		if !e.at.Before(anyAt) {
			anyAt, anyActor = e.at, who
		}
		for _, marker := range markers {
			if strings.Contains(strings.ToLower(line), ": "+marker) && !e.at.Before(at) {
				at, actor = e.at, who
			}
		}
	}
	if !at.IsZero() {
		return at, actor
	}
	if !anyAt.IsZero() {
		return anyAt, anyActor
	}
	return side.UpdatedAt, ""
}

// parseForMerge reads one version of a ticket and refuses what a merge would
// damage. Every .md under tasks/ is routed to the driver, and a README, a
// file with CRLF line ends, or a ticket whose frontmatter only the fallback
// reader understands (it cannot see lists or nested values) must go to git's
// own merge instead.
func parseForMerge(text []byte, which string) (*task.Task, error) {
	if !bytes.HasPrefix(text, []byte("---\n")) {
		if bytes.HasPrefix(text, []byte("---\r\n")) {
			return nil, fmt.Errorf("%s has CRLF line ends", which)
		}
		return nil, fmt.Errorf("%s has no frontmatter, so it is not a ticket", which)
	}
	end := bytes.Index(text[4:], []byte("\n---"))
	if end < 0 {
		return nil, fmt.Errorf("%s has no end to its frontmatter", which)
	}
	front := text[:4+end+1]
	if bytes.Contains(front, []byte("\r\n")) {
		return nil, fmt.Errorf("%s has CRLF line ends", which)
	}
	// a ticket says which task it is: front matter with a title and a state
	// but neither id nor key is some other tool's page
	if !bytes.Contains(front, []byte("\nid:")) && !bytes.Contains(front, []byte("\nkey:")) {
		return nil, fmt.Errorf("%s has neither id nor key, so it is not a ticket", which)
	}
	t, err := task.ParseBytes(text, "")
	if err != nil {
		return nil, fmt.Errorf("%s does not parse: %w", which, err)
	}
	if t.ParsedLeniently {
		return nil, fmt.Errorf("the frontmatter of %s is not valid YAML; a rewrite would drop its lists", which)
	}
	if t.Title == "" || t.State == "" || t.CreatedAt.IsZero() {
		return nil, fmt.Errorf("%s lacks a title, a state or a creation time, so it is not a ticket", which)
	}
	return t, nil
}

// mergeTicket combines two versions of one ticket that both descend from
// base. base may be empty (the ticket was added on both sides). An error
// means "not something to merge by structure": the caller falls back to
// git's plain merge.
func mergeTicket(baseText, oursText, theirsText []byte) (*mergeResult, error) {
	// A fixed order for the two sides, so nothing below depends on which one
	// the caller happened to call "ours": two checkouts merging the same
	// pair get the same bytes.
	firstText, secondText := oursText, theirsText
	if bytes.Compare(theirsText, oursText) < 0 {
		firstText, secondText = theirsText, oursText
	}
	first, err := parseForMerge(firstText, "one version")
	if err != nil {
		return nil, err
	}
	second, err := parseForMerge(secondText, "one version")
	if err != nil {
		return nil, err
	}
	base := &task.Task{}
	hasBase := len(bytes.TrimSpace(baseText)) > 0
	if hasBase {
		if base, err = parseForMerge(baseText, "the common ancestor"); err != nil {
			return nil, err
		}
	}
	if first.Key != "" && second.Key != "" && !strings.EqualFold(first.Key, second.Key) {
		return nil, fmt.Errorf("these are two different tasks (%s and %s) that came to share a file name", first.Key, second.Key)
	}

	res := &mergeResult{}
	baseLog := map[string]bool{}
	for _, e := range logEntriesOf(base) {
		baseLog[e.text] = true
	}

	// With no common ancestor (a Syncthing conflict copy, pin #75) the
	// lines both sides hold are the history they share. A side whose own
	// lines never moved a field did not change it, so a later note there
	// must not outrank the other side's DONE or priority change.
	if !hasBase {
		theirs := map[string]bool{}
		for _, e := range logEntriesOf(second) {
			theirs[e.text] = true
		}
		for _, e := range logEntriesOf(first) {
			if theirs[e.text] {
				baseLog[e.text] = true
			}
		}
	}

	// later says whether the first side's change to a field is the one that
	// stands when both changed it, and when and by whom the other was made.
	// Two changes logged in the same second cannot be told apart by time, so
	// then the greater value stands: a rule that depends on nothing but the
	// two values, and so gives the same answer when the result is merged
	// with either parent again.
	type verdict struct {
		firstWins bool
		at        time.Time
		loser     string
	}
	later := func(f, s string, markers ...string) verdict {
		act := activity
		if !hasBase && len(markers) > 0 {
			act = markedActivity
		}
		fAt, fWho := act(first, baseLog, markers)
		sAt, sWho := act(second, baseLog, markers)
		v := verdict{firstWins: fAt.After(sAt), at: fAt, loser: sWho}
		if fAt.Equal(sAt) {
			v.firstWins = f >= s
		}
		if !v.firstWins {
			v.loser = fWho
		}
		if sAt.After(v.at) {
			v.at = sAt
		}
		return v
	}
	var clashEntries []listEntry
	// pick settles one scalar: the same on both sides, changed on one, or a
	// clash that goes to the side that changed it later
	pick := func(field, b, f, s string, markers ...string) (fromFirst bool) {
		switch {
		case f == s, s == b:
			return true
		case f == b:
			return false
		}
		v := later(f, s, markers...)
		if field != "" {
			won, lost := f, s
			if !v.firstWins {
				won, lost = s, f
			}
			show := func(x string) string {
				if x == "" {
					return "none"
				}
				return x
			}
			who := ""
			if v.loser != "" {
				who = "(set by " + v.loser + ") "
			}
			line := fmt.Sprintf("- %s: Merge: %s %s %soverruled by %s [by merge]", v.at.UTC().Format(time.RFC3339), field, show(lost), who, show(won))
			clashEntries = append(clashEntries, listEntry{text: line, at: v.at.UTC().Truncate(time.Second)})
			res.Overruled = append(res.Overruled, fmt.Sprintf("%s: %s %soverruled by %s", field, show(lost), who, show(won)))
		}
		return v.firstWins
	}

	merged := *first
	merged.Path = ""
	if !pick("title", base.Title, first.Title, second.Title, "title changed from") {
		merged.Title = second.Title
	}
	stateClashed := first.State != second.State && first.State != base.State && second.State != base.State
	stateFromFirst := pick("state", string(base.State), string(first.State), string(second.State), stateMarkers...)
	if !stateFromFirst {
		merged.State = second.State
	}
	// how a ticket ended belongs to the state it ended in, with the link a
	// duplicate carries. Where the two sides hold different states it travels
	// with the state that stands; where they hold the same one, a change on
	// one side stands and a change on both goes to the later (review
	// 2026-12-05: keeping the first side's lost a one-sided `pin dupe`
	// whenever byte order put the other side first)
	switch {
	case first.State != second.State:
		if merged.State == second.State {
			merged.Resolution, merged.DuplicateOf = second.Resolution, second.DuplicateOf
		}
	case !pick("", base.Resolution, first.Resolution, second.Resolution, "Resolved as", "State changed from"):
		merged.Resolution, merged.DuplicateOf = second.Resolution, second.DuplicateOf
	}
	if merged.Resolution != "duplicate" {
		merged.DuplicateOf = ""
	}
	// the plain fields with no log marker: a change on one side stands, and
	// where both changed it the later side wins like any other field
	if !pick("", base.Milestone, first.Milestone, second.Milestone, "milestone ") {
		merged.Milestone = second.Milestone
	}
	if !pick("", base.Component, first.Component, second.Component, "component ") {
		merged.Component = second.Component
	}
	if !pick("priority", fmt.Sprint(base.Priority), fmt.Sprint(first.Priority), fmt.Sprint(second.Priority), "priority ") {
		merged.Priority = second.Priority
	}
	if !pick("assignee", base.Assignee, first.Assignee, second.Assignee, "assigned to", "assignee cleared") {
		merged.Assignee = second.Assignee
	}
	// Two claims made apart under one name (two agent worktrees on one
	// machine are both agent:claude@host) leave the field equal on both
	// sides, so no value was overruled. The log still shows it: each side
	// added a claim of its own.
	if first.Assignee != "" && first.Assignee == second.Assignee && first.Assignee != base.Assignee {
		// a claim counts for a side only if the other side does not hold the
		// very same log line (it reached both by a cherry-pick or an
		// earlier merge): that is one claim, seen twice
		held := func(t *task.Task) map[string]bool {
			m := map[string]bool{}
			for k := range baseLog {
				m[k] = true
			}
			for _, e := range logEntriesOf(t) {
				m[e.text] = true
			}
			return m
		}
		fAt, fClaimed := newClaim(first, held(second))
		sAt, sClaimed := newClaim(second, held(first))
		if fClaimed && sClaimed && !fAt.Equal(sAt) {
			at := fAt
			if sAt.After(at) {
				at = sAt
			}
			line := fmt.Sprintf("- %s: Merge: both sides claimed this ticket as %s [by merge]", at.UTC().Format(time.RFC3339), first.Assignee)
			clashEntries = append(clashEntries, listEntry{text: line, at: at.UTC().Truncate(time.Second)})
			res.Overruled = append(res.Overruled, "assignee: both sides claimed it as "+first.Assignee)
		}
	}
	if !pick("due", stampOf(base.Due), stampOf(first.Due), stampOf(second.Due), "due date", "added due date", "removed due date") {
		merged.Due = second.Due
	}
	// started and completed follow the state: where the state clashed they
	// come from the side whose state stood
	if stateClashed {
		if !stateFromFirst {
			merged.StartedAt, merged.CompletedAt = second.StartedAt, second.CompletedAt
		}
	} else {
		if !pick("", stampOf(base.StartedAt), stampOf(first.StartedAt), stampOf(second.StartedAt), stateMarkers...) {
			merged.StartedAt = second.StartedAt
		}
		if !pick("", stampOf(base.CompletedAt), stampOf(first.CompletedAt), stampOf(second.CompletedAt), stateMarkers...) {
			merged.CompletedAt = second.CompletedAt
		}
	}
	if second.UpdatedAt.After(merged.UpdatedAt) {
		merged.UpdatedAt = second.UpdatedAt
	}
	if merged.Key == "" {
		merged.Key = second.Key
	}
	if merged.From == "" {
		merged.From = second.From // set at creation and never changed
	}
	if merged.LegacyID == 0 {
		merged.LegacyID = second.LegacyID
	}
	// one side was migrated to a key name and the other was not: the task is
	// migrated, and its file must not get its shared number back
	if second.LocalNumber {
		merged.LocalNumber = true
	}
	if merged.LocalNumber {
		merged.ID = 0
	}
	generalLater := func(f, s string) bool { return later(f, s).firstWins }
	merged.Tags = mergeSet(base.Tags, first.Tags, second.Tags)
	merged.ExternalRefs = mergeSet(base.ExternalRefs, first.ExternalRefs, second.ExternalRefs)
	merged.DependsOnKeys = mergeSet(base.DependsOnKeys, first.DependsOnKeys, second.DependsOnKeys)
	merged.ScanAllow = mergeSet(base.ScanAllow, first.ScanAllow, second.ScanAllow)
	sort.Strings(merged.ScanAllow)
	merged.DependsOn = mergeIntSet(base.DependsOn, first.DependsOn, second.DependsOn)
	merged.Meta = mergeMap(base.Meta, first.Meta, second.Meta, generalLater)
	merged.Extra = mergeMap(base.Extra, first.Extra, second.Extra, generalLater)

	// The body, section by section: the first side's order, with the
	// second's new sections placed after the one they followed there.
	baseSections, firstSections, secondSections := splitBody(base.Body), splitBody(first.Body), splitBody(second.Body)
	sectionKeys := func(list []mergeSection) []string {
		keys := make([]string, 0, len(list))
		for _, s := range list {
			keys = append(keys, s.key)
		}
		return keys
	}
	orderFrom, addFrom := firstSections, secondSections
	if containsAll(sectionKeys(secondSections), sectionKeys(firstSections)) && !containsAll(sectionKeys(firstSections), sectionKeys(secondSections)) {
		orderFrom, addFrom = secondSections, firstSections // the side that has every section sets the order
	}
	var order []string
	for _, s := range orderFrom {
		order = append(order, s.key)
	}
	inOrder := func(k string) bool {
		for _, x := range order {
			if x == k {
				return true
			}
		}
		return false
	}
	for i, s := range addFrom {
		if inOrder(s.key) {
			continue
		}
		at := 0
		if i > 0 {
			for j, k := range order {
				if k == addFrom[i-1].key {
					at = j + 1
				}
			}
		}
		order = append(order[:at], append([]string{s.key}, order[at:]...)...)
	}
	logKey := "## Log\x001"
	if len(clashEntries) > 0 && !inOrder(logKey) {
		order = append(order, logKey)
	}

	var blocks []string
	for _, key := range order {
		b, inB := sectionByKey(baseSections, key)
		f, inF := sectionByKey(firstSections, key)
		s, inS := sectionByKey(secondSections, key)
		if key == "" {
			inB = hasBase // the text above the first section always "exists"
		}
		forced := key == logKey && len(clashEntries) > 0 // the clash has to be written somewhere

		// A part that neither side changed, or that only one side changed,
		// is carried over exactly as it is.
		if !forced {
			switch {
			case inB && !inF && inS && s.text == b.text, inB && !inS && inF && f.text == b.text:
				continue // one side removed it and the other left it alone
			case inF && !inS && !inB, inF && inS && f.text == s.text, inF && inS && inB && s.text == b.text:
				blocks = append(blocks, f.render())
				continue
			case inS && !inF && !inB, inF && inS && inB && f.text == b.text:
				blocks = append(blocks, s.render())
				continue
			}
		}

		heading := f.heading
		if !inF {
			heading = s.heading
		}
		if forced && heading == "" {
			heading = "## Log"
		}
		var text string
		switch heading {
		case "## Log", "## Notes", "## Acceptance":
			checkbox := heading == "## Acceptance"
			bLead, bEntries := splitEntries(b.text, checkbox)
			fLead, fEntries := splitEntries(f.text, checkbox)
			sLead, sEntries := splitEntries(s.text, checkbox)
			var extra []listEntry
			if key == logKey {
				extra = clashEntries
			}
			entries, entryConflict := mergeEntries(bEntries, fEntries, sEntries, checkbox, !checkbox, extra)
			lead, conflict := mergeProse(bLead, fLead, sLead)
			if conflict || entryConflict {
				res.Conflicts = append(res.Conflicts, heading)
			}
			lines := make([]string, 0, len(entries))
			for _, e := range entries {
				lines = append(lines, e.text)
			}
			text = joinLead(lead, strings.Join(lines, "\n"))
		case "":
			text = mergePreamble(base, first, second, &merged, b.text, f.text, s.text, res)
		default:
			var conflict bool
			text, conflict = mergeProse(b.text, f.text, s.text)
			if conflict {
				res.Conflicts = append(res.Conflicts, heading)
			}
		}
		blocks = append(blocks, mergeSection{heading: heading, text: text}.render())
	}
	merged.Body = joinBlocks(blocks...)

	out, err := merged.Render()
	if err != nil {
		return nil, err
	}
	res.Text = out
	return res, nil
}

// joinLead puts the text that leads a list back in front of it: straight on
// when that text is itself list items (a plain "- item" above the boxes),
// after a blank line when it is prose.
func joinLead(lead, list string) string {
	if lead == "" || list == "" {
		return lead + list
	}
	if strings.HasPrefix(strings.TrimSpace(lastLine(lead)), "- ") {
		return lead + "\n" + list
	}
	return lead + "\n\n" + list
}

// mergePreamble merges the text above the first section when both sides
// changed it. The H1 normally repeats the title, which is merged as a field;
// then it is set from the merged title. An H1 that says something else on
// any side is the author's own text and is merged like any other line.
func mergePreamble(base, first, second, merged *task.Task, b, f, s string, res *mergeResult) string {
	strip := func(text, title string) (rest string, had, mirrors bool) {
		lines := strings.Split(text, "\n")
		for i, l := range lines {
			if strings.HasPrefix(l, "# ") {
				rest = strings.Trim(strings.Join(append(lines[:i:i], lines[i+1:]...), "\n"), "\n")
				return rest, true, strings.TrimSpace(strings.TrimPrefix(l, "# ")) == strings.TrimSpace(title)
			}
		}
		return text, false, true
	}
	bRest, _, bMirrors := strip(b, base.Title)
	fRest, fHad, fMirrors := strip(f, first.Title)
	sRest, sHad, sMirrors := strip(s, second.Title)
	if !(bMirrors && fMirrors && sMirrors) {
		text, conflict := mergeProse(b, f, s)
		if conflict {
			res.Conflicts = append(res.Conflicts, "the text above the first section")
		}
		return text
	}
	rest, conflict := mergeProse(bRest, fRest, sRest)
	if conflict {
		res.Conflicts = append(res.Conflicts, "the text above the first section")
	}
	h1 := ""
	if fHad || sHad {
		h1 = "# " + merged.Title
	}
	return joinBlocks(h1, rest)
}

// hasConflictMarkers reports git conflict markers in a ticket's text: an
// opening and a closing marker, outside any fenced code block (a ticket
// about merging may well quote them).
func hasConflictMarkers(text string) bool {
	fences := balancedFences(text)
	inFence, opened := false, false
	for _, line := range strings.Split(text, "\n") {
		if fences && fenceLine(line) {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if strings.HasPrefix(line, "<<<<<<< ") {
			opened = true
		}
		if opened && strings.HasPrefix(line, ">>>>>>> ") {
			return true
		}
	}
	return false
}

// newClaim reports whether a side holds a claim ("Assigned to") that is not
// among the known log lines, and when it was made.
func newClaim(side *task.Task, known map[string]bool) (time.Time, bool) {
	var at time.Time
	found := false
	for _, e := range logEntriesOf(side) {
		line := strings.SplitN(e.text, "\n", 2)[0]
		if !known[e.text] && strings.Contains(line, ": Assigned to ") {
			at, found = e.at, true
		}
	}
	return at, found
}

// openClashes returns what a merge settled that a person has not yet
// acknowledged: a state clash that involved DONE, and a clash of claims (two
// people each took the ticket, or one took it and the other cleared it).
// Each is "" when there is none.
//
// A confirmation acknowledges a clash it names and that came before it. Being
// later in the log is not enough: a merge can bring in a clash stamped
// earlier than a confirmation someone already made of another one. Naming it
// is not enough either: the same two people can clash again afterwards.
func openClashes(body string) (done, claim string) {
	type confirm struct {
		line string
		at   time.Time
	}
	var confirms []confirm
	type clash struct {
		kind, what string
		at         time.Time
	}
	var clashes []clash
	for _, s := range splitBody(body) {
		if s.heading != "## Log" {
			continue
		}
		_, entries := splitEntries(s.text, false)
		for _, e := range entries {
			line := strings.SplitN(e.text, "\n", 2)[0]
			switch {
			case strings.Contains(line, ": "+mergeConfirmNote):
				confirms = append(confirms, confirm{line, e.at})
			case mergeBothClaimed.MatchString(line):
				m := mergeBothClaimed.FindStringSubmatch(line)
				clashes = append(clashes, clash{"claim", "both sides claimed it as " + m[1], e.at})
			default:
				m := mergeClashLine.FindStringSubmatch(line)
				if m == nil {
					continue
				}
				what := fmt.Sprintf("%s overruled by %s", m[2], m[3])
				switch {
				case m[1] == "state" && (strings.EqualFold(m[2], "DONE") || strings.EqualFold(m[3], "DONE")):
					clashes = append(clashes, clash{"done", what, e.at})
				case m[1] == "assignee" && m[2] != "none":
					// someone's claim did not stand: another person's did,
					// or the ticket was unassigned
					clashes = append(clashes, clash{"claim", what, e.at})
				}
			}
		}
	}
	for _, c := range clashes {
		confirmed := false
		for _, cf := range confirms {
			// it names this clash, and was made after it: the same two
			// people clashing again later is a new clash
			if strings.Contains(cf.line, "("+c.what+")") && !cf.at.Before(c.at) {
				confirmed = true
			}
		}
		if confirmed {
			continue
		}
		if c.kind == "done" {
			done = c.what
		} else {
			claim = c.what
		}
	}
	return done, claim
}

// unconfirmedDoneClash is the DONE half of openClashes.
func unconfirmedDoneClash(body string) string {
	done, _ := openClashes(body)
	return done
}
