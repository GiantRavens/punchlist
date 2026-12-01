package cmd

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"punchlist/task"

	"github.com/spf13/cobra"
)

// `pin events` (pin #23): what changed in a scope, as one list across every
// ticket. It answers "what happened while I was away" and "what did that
// pull bring" without a reader walking each file: fleet sensors, a session
// starting up, and a person after `git pull`.
//
// Nothing is recorded for it. A ticket already keeps its own history: every
// pin write adds a stamped line to ## Log, a note adds one to ## Notes, and
// the frontmatter carries updated_at. An event is one of those lines, read
// back and given a kind.
//
// Two ways to say "since":
//
//   --since WHEN  by the clock: entries stamped at or after WHEN.
//   --rev REV     by what arrived: entries the tickets hold now that they
//                 did not hold at commit REV. After a pull this is the one
//                 that is right, because a colleague's change made last week
//                 and pulled today is new here and old by the clock.

// event is one thing that happened to one ticket.
type event struct {
	Time  time.Time `json:"time"`
	ID    int       `json:"id"`
	Key   string    `json:"key,omitempty"`
	Title string    `json:"title"`
	// Kind is one of eventKinds.
	Kind    string `json:"kind"`
	Actor   string `json:"actor,omitempty"`
	Message string `json:"message"`
	// From and To are the two values of a change that has them: a state, a
	// priority, an assignee.
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	// State and Assignee are the ticket's as it stands now, so a reader can
	// drop events on tickets that are finished without a second call.
	State      task.State `json:"state,omitempty"`
	Assignee   string     `json:"assignee,omitempty"`
	Visibility string     `json:"visibility,omitempty"`
	Path       string     `json:"path,omitempty"`
}

// eventKinds lists every kind, in the order help prints them.
var eventKinds = []string{
	"created",   // the ticket was made
	"state",     // its state changed (from, to)
	"priority",  // its priority changed (from, to)
	"due",       // its due date was set or changed
	"assigned",  // it was claimed, assigned or released (from, to)
	"note",      // a note was added
	"shared",    // it was shared, or made private
	"closed",    // a commit with Closes-Pin closed it
	"merge",     // a merge settled a clash on it, or one was confirmed
	"unblocked", // the last ticket it waited on is done (derived, not a log line)
	"edited",    // it changed and no log line says how (a tag, a hand edit)
	"removed",   // with --rev: the ticket was there at REV and is gone
	"log",       // any other log line
}

var (
	stateChangeRe    = regexp.MustCompile(`(?i)^state changed from (\S+) to (\S+)$`)
	priorityChangeRe = regexp.MustCompile(`(?i)^priority changed from (\S+) to (\S+)$`)
	prioritySetRe    = regexp.MustCompile(`(?i)^priority set to (\S+)$`)
	priorityClearRe  = regexp.MustCompile(`(?i)^priority cleared \(was (\S+)\)$`)
	assignedRe       = regexp.MustCompile(`^Assigned to (\S+)(?: \(was ([^)]+)\))?$`)
	assignClearedRe  = regexp.MustCompile(`^Assignee cleared \(was ([^)]+)\)$`)
)

// classify gives a log message its kind and, where the message carries them,
// the two values of the change.
func classify(message string) (kind, from, to string) {
	first, _, _ := strings.Cut(message, "\n")
	lower := strings.ToLower(first)
	switch {
	case lower == "created task":
		return "created", "", ""
	case stateChangeRe.MatchString(first):
		m := stateChangeRe.FindStringSubmatch(first)
		return "state", m[1], m[2]
	case priorityChangeRe.MatchString(first):
		m := priorityChangeRe.FindStringSubmatch(first)
		return "priority", m[1], m[2]
	case prioritySetRe.MatchString(first):
		return "priority", "", prioritySetRe.FindStringSubmatch(first)[1]
	case priorityClearRe.MatchString(first):
		return "priority", priorityClearRe.FindStringSubmatch(first)[1], ""
	case assignedRe.MatchString(first):
		m := assignedRe.FindStringSubmatch(first)
		return "assigned", m[2], m[1]
	case assignClearedRe.MatchString(first):
		return "assigned", assignClearedRe.FindStringSubmatch(first)[1], ""
	case strings.HasPrefix(lower, "added due date") || strings.HasPrefix(lower, "due date ") || strings.HasPrefix(lower, "removed due date"):
		return "due", "", ""
	case strings.HasPrefix(lower, "shared:") || strings.HasPrefix(lower, "made private") || strings.HasPrefix(lower, "moved to private"):
		return "shared", "", ""
	case strings.HasPrefix(lower, "closed by commit"):
		return "closed", "", ""
	case strings.HasPrefix(lower, "merge:") || strings.HasPrefix(lower, "merge clash"):
		return "merge", "", ""
	}
	return "log", "", ""
}

// ticketEntry is a stamped line of a ticket's log or notes.
type ticketEntry struct {
	text string // the whole entry, as identity
	at   time.Time
	note bool
}

// entriesOf reads the log and the notes of a ticket body.
func entriesOf(body string) []ticketEntry {
	var out []ticketEntry
	for _, s := range splitBody(body) {
		if s.heading != "## Log" && s.heading != "## Notes" {
			continue
		}
		_, entries := splitEntries(s.text, false)
		for _, e := range entries {
			out = append(out, ticketEntry{text: e.text, at: e.at, note: s.heading == "## Notes"})
		}
	}
	return out
}

// eventOf turns an entry of a ticket into an event.
func eventOf(t *task.Task, e ticketEntry) event {
	message := entryStamp.ReplaceAllString(e.text, "")
	ev := baseEvent(t)
	ev.Time = e.at
	if e.note {
		// a note is its author's words to the last character: a note that
		// ends "[by someone]" was not written by them
		ev.Kind, ev.Message = "note", message
		return ev
	}
	first, rest, multi := strings.Cut(message, "\n")
	actor, first := logLineActor(first)
	if multi {
		message = first + "\n" + rest
	} else {
		message = first
	}
	ev.Actor, ev.Message = actor, message
	ev.Kind, ev.From, ev.To = classify(message)
	return ev
}

func baseEvent(t *task.Task) event {
	return event{ID: t.ID, Key: t.Key, Title: t.Title, State: t.State, Assignee: t.Assignee, Path: t.Path}
}

// identitiesOf gives every name a ticket answers to across two versions of a
// scope: its key, the shared number it has, and the shared number it had
// before the scope moved to keys. A ticket as it was before `pin keys
// --apply` has only a number; the same ticket after has a key and that
// number as legacy_id, and the two must be seen as one.
func identitiesOf(t *task.Task) []string {
	var ids []string
	if t.Key != "" {
		ids = append(ids, "k:"+strings.ToLower(t.Key))
	}
	if t.LegacyID > 0 {
		ids = append(ids, "n:"+strconv.Itoa(t.LegacyID))
	}
	if !t.LocalNumber && (t.ID != 0 || t.Key == "") {
		ids = append(ids, "n:"+strconv.Itoa(t.ID))
	}
	return ids
}

// isTicket tells a ticket from another markdown file under tasks/ (a
// README, loose notes): the lenient reader gives those no identity and no
// creation time.
func isTicket(t *task.Task) bool {
	return t.Key != "" || t.ID != 0 || !t.CreatedAt.IsZero()
}

var relativeSince = regexp.MustCompile(`^(\d+)\s*(m|min|h|d|w)$`)

// parseSince reads a moment: a duration back from now (90m, 36h, 3d, 2w),
// "today", "yesterday", a date, a date and time, or an RFC 3339 stamp. A
// date without a zone is read in the local zone.
func parseSince(text string, now time.Time) (time.Time, error) {
	s := strings.ToLower(strings.TrimSpace(text))
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch s {
	case "":
		return time.Time{}, fmt.Errorf("--since needs a value")
	case "today":
		return midnight, nil
	case "yesterday":
		return midnight.AddDate(0, 0, -1), nil
	}
	if m := relativeSince.FindStringSubmatch(s); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil || n > 100000 || (m[2] == "w" && n > 10000) {
			return time.Time{}, fmt.Errorf("--since %q is out of range", text)
		}
		switch m[2] {
		case "m", "min":
			return now.Add(-time.Duration(n) * time.Minute), nil
		case "h":
			return now.Add(-time.Duration(n) * time.Hour), nil
		case "d":
			return now.AddDate(0, 0, -n), nil
		default:
			return now.AddDate(0, 0, -7*n), nil
		}
	}
	raw := strings.TrimSpace(text)
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, nil
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, raw, now.Location()); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("cannot read --since %q: give a span (90m, 36h, 3d, 2w), today, yesterday, a date (2026-12-01), a date and time, or an RFC 3339 stamp. For a git commit use --rev", text)
}

// scopeTickets loads every ticket of the scope at root.
func scopeTickets(root string) []*task.Task {
	var out []*task.Task
	_ = filepath.WalkDir(filepath.Join(root, "tasks"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".md") || shadowedByPrivate(filepath.Join(root, "tasks"), path) {
			return nil
		}
		t, err := task.Parse(path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error parsing task file %s: %v\n", path, err)
			return nil
		}
		if !isTicket(t) {
			return nil
		}
		hydrate(root, t)
		out = append(out, t)
		return nil
	})
	return out
}

// oldTicket is what --rev needs to know of a ticket as it was.
type oldTicket struct {
	raw string
	// entries counts each stamped line by its text: two notes that read the
	// same, written in the same second, are two
	entries map[string]int
	task    *task.Task
	claimed bool // a ticket in the checkout answers to it
}

// ticketsAt reads the scope's tickets as commit rev held them, by identity.
func ticketsAt(root, rev string) (map[string]*oldTicket, error) {
	top, err := gitTopLevel(root)
	if err != nil {
		return nil, fmt.Errorf("--rev needs a git work tree: %w", err)
	}
	if strings.HasPrefix(rev, "-") || strings.ContainsAny(rev, "\n\r\x00") {
		return nil, fmt.Errorf("--rev %q is not a revision", rev)
	}
	commit, err := git(top, "rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}")
	if err != nil || commit == "" {
		return nil, fmt.Errorf("--rev %q names no commit in this repository", rev)
	}
	// both spellings resolved: a scope reached through a symlink still has
	// to sit under the work tree git names
	realRoot, realTop := root, top
	if r, err := filepath.EvalSymlinks(root); err == nil {
		realRoot = r
	}
	if r, err := filepath.EvalSymlinks(top); err == nil {
		realTop = r
	}
	rel, err := filepath.Rel(realTop, filepath.Join(realRoot, "tasks"))
	if err != nil || strings.HasPrefix(rel, "..") {
		return nil, fmt.Errorf("the scope at %s is not inside the work tree %s", root, top)
	}
	rel = filepath.ToSlash(rel)
	// Blobs are asked for by object id. Asked for as "<commit>:<path>", git
	// walks the tree once per name, which made a scope of 15,000 tickets
	// take twelve seconds; by id the same read takes a twentieth of one.
	listing, err := git(top, "ls-tree", "-r", "-z", "--full-tree", commit, "--", rel)
	if err != nil {
		return nil, err
	}
	var paths, oids []string
	for _, line := range strings.Split(listing, "\x00") {
		meta, p, found := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		if !found || len(fields) != 3 || fields[1] != "blob" || !strings.HasSuffix(p, ".md") {
			continue
		}
		paths, oids = append(paths, p), append(oids, fields[2])
	}
	blobs, err := gitBlobs(top, "", oids)
	if err != nil {
		return nil, err
	}
	old := map[string]*oldTicket{}
	for i, p := range paths {
		raw, ok := blobs[oids[i]]
		if !ok {
			continue
		}
		t, err := task.ParseBytes([]byte(raw), filepath.Join(top, filepath.FromSlash(p)))
		if err != nil || !isTicket(t) {
			continue // not a ticket (a README under tasks/), so not one to compare
		}
		o := &oldTicket{raw: raw, entries: map[string]int{}, task: t}
		for _, e := range entriesOf(t.Body) {
			o.entries[e.text]++
		}
		for _, id := range identitiesOf(t) {
			if _, taken := old[id]; !taken {
				old[id] = o
			}
		}
	}
	return old, nil
}

// eventQuery is what was asked for.
type eventQuery struct {
	since    time.Time // zero: no clock bound
	rev      string    // empty: no commit to compare with
	kinds    map[string]bool
	by       string // an actor: a bare name, or name@host
	others   bool   // leave out what the caller did
	assignee string // tickets held by, or events that hand a ticket to
	limit    int
}

// collectEvents builds the list, oldest first.
func collectEvents(root string, q eventQuery, now time.Time) ([]event, error) {
	tickets := scopeTickets(root)
	_, sharing := sharingScope(root)

	var old map[string]*oldTicket
	if q.rev != "" {
		var err error
		if old, err = ticketsAt(root, q.rev); err != nil {
			return nil, err
		}
	}
	visibilityOfTicket := func(t *task.Task) string {
		if !sharing {
			return ""
		}
		return visibilityOf(root, t.Path)
	}

	var events []event
	var considered []*task.Task // the tickets this query is about
	for _, t := range tickets {
		private := sharing && isPrivatePath(root, t.Path)
		visibility := visibilityOfTicket(t)
		var was *oldTicket
		if q.rev != "" {
			for _, id := range identitiesOf(t) {
				if o, ok := old[id]; ok {
					was = o
					o.claimed = true
					break
				}
			}
			// a private ticket is not in any commit, so there is nothing to
			// compare it with: --rev is about what git carried. (One that
			// was shared at REV and has been made private since is claimed
			// above, so it is not reported as removed either.)
			if private {
				continue
			}
		}
		considered = append(considered, t)

		seen := map[string]int{}
		found := 0
		for _, e := range entriesOf(t.Body) {
			if was != nil {
				seen[e.text]++
				if seen[e.text] <= was.entries[e.text] {
					continue
				}
			}
			if !q.since.IsZero() && e.at.Before(q.since) {
				continue
			}
			ev := eventOf(t, e)
			ev.Visibility = visibility
			events = append(events, ev)
			found++
		}

		// a change no line accounts for: tags, a hand edit, an older pin
		if found == 0 {
			changed := true
			if was != nil {
				changed = false
				if cur, err := os.ReadFile(t.Path); err == nil {
					changed = strings.ReplaceAll(string(cur), "\r\n", "\n") != strings.ReplaceAll(was.raw, "\r\n", "\n")
				}
			}
			if changed && (q.since.IsZero() || !t.UpdatedAt.Before(q.since)) {
				ev := baseEvent(t)
				ev.Time, ev.Kind, ev.Visibility = t.UpdatedAt, "edited", visibility
				ev.Message = "Changed with no log line (a tag, a dependency, or an edit by hand)"
				events = append(events, ev)
			}
		}
	}

	if q.rev != "" && (q.since.IsZero() || !now.Before(q.since)) {
		var gone []*oldTicket
		listed := map[*oldTicket]bool{}
		for _, o := range old {
			if !o.claimed && !listed[o] {
				listed[o] = true
				gone = append(gone, o)
			}
		}
		sort.Slice(gone, func(i, j int) bool { return gone[i].task.Path < gone[j].task.Path })
		for _, o := range gone {
			ev := baseEvent(o.task)
			if o.task.LocalNumber {
				// the number was this checkout's; the index may still hold it
				ev.ID = scopeIndex(root).byKey[strings.ToLower(o.task.Key)]
			}
			ev.Path = ""
			ev.Time, ev.Kind = now, "removed"
			ev.Message = "Was in " + q.rev + " and is not in this checkout"
			events = append(events, ev)
		}
	}

	for _, ev := range unblockedBy(tickets, considered, events) {
		if t := ticketAt(considered, ev.Path); t != nil {
			ev.Visibility = visibilityOfTicket(t)
		}
		events = append(events, ev)
	}

	// Stamps are whole seconds, so ties are common. Within one ticket and
	// one second: its creation first, then the other log lines, then notes
	// (a note is typed after the command that made the ticket or moved it),
	// then what was worked out from them.
	rank := func(ev event) int {
		switch ev.Kind {
		case "created":
			return 0
		case "note":
			return 2
		case "unblocked", "edited", "removed":
			return 3
		}
		return 1
	}
	sort.SliceStable(events, func(i, j int) bool {
		if !events[i].Time.Equal(events[j].Time) {
			return events[i].Time.Before(events[j].Time)
		}
		if events[i].ID != events[j].ID {
			return events[i].ID < events[j].ID
		}
		return rank(events[i]) < rank(events[j])
	})

	me := actorName(currentActor())
	var kept []event
	for _, ev := range events {
		if len(q.kinds) > 0 && !q.kinds[ev.Kind] {
			continue
		}
		if q.by != "" && !assigneeMatches(ev.Actor, q.by) {
			continue
		}
		if q.others && ev.Actor != "" && strings.EqualFold(actorName(ev.Actor), me) {
			continue
		}
		if q.assignee != "" && !assigneeMatches(ev.Assignee, q.assignee) && !(ev.Kind == "assigned" && assigneeMatches(ev.To, q.assignee)) {
			continue
		}
		kept = append(kept, ev)
	}
	if q.limit > 0 && len(kept) > q.limit {
		kept = kept[len(kept)-q.limit:]
	}
	return kept, nil
}

func ticketAt(tickets []*task.Task, path string) *task.Task {
	for _, t := range tickets {
		if t.Path == path {
			return t
		}
	}
	return nil
}

// unblockedBy derives the events no log line records: a ticket that was
// waiting became ready because the last ticket it depends on was finished
// within the window. It is stamped with that finish, and named for it.
//
// all is every ticket of the scope (a dependency may be private); waiting is
// the tickets that may be reported. A ticket is reported only if it can in
// fact be started (TODO or BEGUN: a blocked or deferred one is not "ready"),
// and only if it existed when the dependency was finished: one created
// afterwards was never waiting.
func unblockedBy(tickets, waiting []*task.Task, events []event) []event {
	catalog, err := loadStateCatalog()
	if err != nil {
		return nil
	}
	byID := map[int]*task.Task{}
	for _, t := range tickets {
		byID[t.ID] = t
	}
	finished := map[int]event{} // ticket number -> the latest event that finished it
	for _, ev := range events {
		if (ev.Kind == "state" && stateRole(catalog, task.State(ev.To)) == "DONE") || ev.Kind == "closed" {
			if t, ok := byID[ev.ID]; ok && stateRole(catalog, t.State) == "DONE" {
				if prev, seen := finished[ev.ID]; !seen || ev.Time.After(prev.Time) {
					finished[ev.ID] = ev
				}
			}
		}
	}
	if len(finished) == 0 {
		return nil
	}
	var out []event
	for _, t := range waiting {
		if len(t.DepNumbers) == 0 || !isTaskReady(t, byID, catalog) {
			continue
		}
		if role := stateRole(catalog, t.State); role != "TODO" && role != "BEGUN" {
			continue
		}
		var last *event
		for _, dep := range t.DepNumbers {
			if ev, ok := finished[dep]; ok && (last == nil || ev.Time.After(last.Time)) {
				e := ev
				last = &e
			}
		}
		if last == nil || !t.CreatedAt.Before(last.Time.Add(time.Second)) {
			continue
		}
		ev := baseEvent(t)
		ev.Time, ev.Kind, ev.Actor = last.Time, "unblocked", last.Actor
		ref := "#" + strconv.Itoa(last.ID)
		if last.Key != "" {
			ref += " (" + last.Key + ")"
		}
		ev.Message = "Ready to start: " + ref + " is done"
		out = append(out, ev)
	}
	return out
}

// eventsReply is the --json shape.
type eventsReply struct {
	Since  *time.Time `json:"since,omitempty"`
	Rev    string     `json:"rev,omitempty"`
	Until  time.Time  `json:"until"`
	Count  int        `json:"count"`
	Events []event    `json:"events"`
}

func summaryOf(ev event) string {
	switch {
	case ev.Kind == "priority" && ev.From == "":
		return "set to " + ev.To
	case ev.Kind == "priority" && ev.To == "":
		return "cleared (was " + ev.From + ")"
	case ev.Kind == "state" || ev.Kind == "priority":
		return ev.From + " -> " + ev.To
	case ev.Kind == "assigned" && ev.To == "":
		return "released (was " + ev.From + ")"
	case ev.Kind == "assigned" && ev.From != "":
		return "to " + ev.To + " (was " + ev.From + ")"
	case ev.Kind == "assigned":
		return "to " + ev.To
	}
	first, _, more := strings.Cut(ev.Message, "\n")
	if len([]rune(first)) > 72 {
		first = string([]rune(first)[:71]) + "…"
	} else if more {
		first += " …"
	}
	return first
}

func newEventsCmd() *cobra.Command {
	var since, rev, kind, by string
	var jsonOut, others, mine bool
	var limit int
	cmd := &cobra.Command{
		Use:   "events",
		Short: "List what changed across the scope's tickets (--since WHEN, or --rev COMMIT after a pull)",
		Long: "Lists what happened to the scope's tickets, oldest first, one line per event. Nothing is\n" +
			"recorded for this: the events are read from each ticket's ## Log and ## Notes and from updated_at.\n\n" +
			"  --since WHEN   by the clock. WHEN is a span back from now (90m, 36h, 3d, 2w), today, yesterday,\n" +
			"                 a date (2026-12-01), a date and time, or an RFC 3339 stamp. Default: 24h.\n" +
			"  --rev COMMIT   by what arrived: everything the tickets hold now that they did not hold at\n" +
			"                 COMMIT. After a pull, `pin events --rev ORIG_HEAD` lists what the pull brought,\n" +
			"                 however long ago it was written. Private tickets are left out: git never held them.\n" +
			"                 With --since as well, both must hold.\n\n" +
			"Kinds: " + strings.Join(eventKinds, ", ") + ".\n" +
			"`unblocked` is worked out, not read: a ticket whose last open dependency was finished in the window.\n" +
			"`edited` stands for a change no log line explains (a tag, a dependency, an edit by hand).\n\n" +
			"--json prints {since, rev, until, count, events: [{time, id, key, title, kind, actor, message,\n" +
			"from, to, state, assignee, visibility, path}]}; state and assignee are the ticket's as it stands now.",
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			root, err := punchlistRoot()
			if err != nil {
				if printNotPunchlistError(err) {
					return
				}
				failf("Error: %v\n", err)
				return
			}
			now := time.Now()
			q := eventQuery{rev: strings.TrimSpace(rev), by: strings.TrimPrefix(strings.TrimSpace(by), "@"), others: others, limit: limit}
			if cmd.Flags().Changed("rev") && q.rev == "" {
				failf("--rev needs a commit\n")
				return
			}
			if cmd.Flags().Changed("by") && q.by == "" {
				failf("--by needs a name\n")
				return
			}
			if limit < 0 {
				failf("--limit must be 0 or more\n")
				return
			}
			if cmd.Flags().Changed("since") || q.rev == "" {
				if !cmd.Flags().Changed("since") {
					since = "24h"
				}
				if q.since, err = parseSince(since, now); err != nil {
					failf("%v\n", err)
					return
				}
				// log stamps are whole seconds: a cutoff inside a second
				// would leave out the lines written earlier in it
				q.since = q.since.Truncate(time.Second)
			}
			if mine {
				q.assignee = actorName(currentActor())
				if q.assignee == "" {
					failf("--mine needs a name, and yours is empty (PIN_ACTOR=%q)\n", os.Getenv("PIN_ACTOR"))
					return
				}
			}
			if strings.TrimSpace(kind) != "" {
				q.kinds = map[string]bool{}
				known := map[string]bool{}
				for _, k := range eventKinds {
					known[k] = true
				}
				for _, k := range strings.Split(kind, ",") {
					k = strings.ToLower(strings.TrimSpace(k))
					if k == "" {
						continue
					}
					if !known[k] {
						failf("unknown kind %q; the kinds are: %s\n", k, strings.Join(eventKinds, ", "))
						return
					}
					q.kinds[k] = true
				}
				if len(q.kinds) == 0 {
					failf("--kind names no kind; the kinds are: %s\n", strings.Join(eventKinds, ", "))
					return
				}
			}

			events, err := collectEvents(root, q, now)
			if err != nil {
				failf("Error: %v\n", err)
				return
			}

			if jsonOut {
				reply := eventsReply{Rev: q.rev, Until: now, Count: len(events), Events: events}
				if reply.Events == nil {
					reply.Events = []event{}
				}
				if !q.since.IsZero() {
					reply.Since = &q.since
				}
				out, err := json.MarshalIndent(reply, "", "  ")
				if err != nil {
					failf("Error encoding JSON: %v\n", err)
					return
				}
				fmt.Println(string(out))
				return
			}

			var window []string
			if !q.since.IsZero() {
				window = append(window, "since "+q.since.Local().Format("2006-01-02 15:04"))
			}
			if q.rev != "" {
				window = append(window, "not in "+q.rev)
			}
			if len(events) == 0 {
				fmt.Printf("No events %s.\n", strings.Join(window, ", "))
				return
			}
			fmt.Printf("%d event(s) %s\n", len(events), strings.Join(window, ", "))
			idWidth := 1
			for _, ev := range events {
				if w := len(strconv.Itoa(ev.ID)); w > idWidth {
					idWidth = w
				}
			}
			for _, ev := range events {
				who := ""
				if ev.Actor != "" {
					who = "  [" + ev.Actor + "]"
				}
				ref := fmt.Sprintf("#%-*d", idWidth, ev.ID)
				if ev.ID == 0 && ev.Key != "" {
					ref = ev.Key // gone from this checkout, and its number with it
				}
				line := fmt.Sprintf("%s  %s  %-9s  %s%s  | %s",
					ev.Time.Local().Format("2006-01-02 15:04"), ref, ev.Kind, summaryOf(ev), who,
					truncateWithEllipsis(ev.Title, 48))
				fmt.Println(stripControl(strings.ReplaceAll(line, "\n", " ")))
			}
		},
	}
	cmd.Flags().StringVar(&since, "since", "", "events at or after this moment: 90m, 36h, 3d, 2w, today, yesterday, a date, or an RFC 3339 stamp (default 24h)")
	cmd.Flags().StringVar(&rev, "rev", "", "events the tickets did not hold at this git commit (ORIG_HEAD after a pull)")
	cmd.Flags().StringVar(&kind, "kind", "", "only these kinds, comma separated (see the list above)")
	cmd.Flags().StringVar(&by, "by", "", "only events made by this actor (a bare name matches any host)")
	cmd.Flags().BoolVar(&others, "others", false, "leave out what you did yourself (a note names no author, so notes stay)")
	cmd.Flags().BoolVar(&mine, "mine", false, "only tickets assigned to you, and events that assign one to you")
	cmd.Flags().IntVar(&limit, "limit", 0, "at most this many, the newest")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print JSON")
	return cmd
}
