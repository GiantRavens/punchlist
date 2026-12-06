package cmd

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"punchlist/config"
	"punchlist/task"
	"regexp"
	"strings"
	"time"
)

// options extracted from creation modifiers
type createOptions struct {
	priority   int
	due        *time.Time
	tags       []string
	state      string
	depends    []int
	from       string // as typed after from:
	milestone  string
	component  string
	resolution string // as typed after as:
}

// ticketScaffold seeds the body of a --ticket task with the three
// sections a substantive pin needs: what's wrong (Problem), how it gets
// fixed (Approach), and a testable post-condition proving it durably
// landed (Acceptance). The single unchecked criterion is parseAcceptance-
// compatible so `pin acceptance`/`pin check` work immediately. ## Log is
// appended by the normal addLog path, and `pin note` creates ## Notes on
// demand — both land after these sections. (pin #17, decision-0100.)
const ticketScaffold = `## Problem

(what's wrong + root cause + evidence — fill with ` + "`pin problem <id> \"...\"`" + `)

## Approach

(the fix — fill with ` + "`pin approach <id> \"...\"`" + `)

## Acceptance

- [ ] (testable post-condition that proves the fix durably landed — add with ` + "`pin acceptance add <id> \"...\"`" + `)`

// create a task from free-form args
func createTaskFromArgs(args []string) error {
	args, flags, err := parseCreateFlags(args)
	if err != nil {
		return err
	}
	// read and validate a --body-file before anything is allocated or locked,
	// so a bad body creates no task (and stdin is read exactly once)
	if flags.bodyFile != "" {
		text, err := readTextSource(flags.bodyFile)
		if err != nil {
			return fmt.Errorf("--body-file: %w", err)
		}
		if strings.TrimSpace(text) == "" {
			return fmt.Errorf("--body-file %s is empty", flags.bodyFile)
		}
		flags.bodyText = text
	}
	if _, err := composeTaskBody("check", flags); err != nil {
		return err
	}
	targetPath, remaining := extractTargetPath(args)
	if len(remaining) == 0 {
		return fmt.Errorf("missing title")
	}

	startDir := ""
	if targetPath == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("could not get current working directory: %w", err)
		}
		startDir = cwd
	} else {
		root, err := punchlistRootFromPath(targetPath)
		if err != nil {
			return err
		}
		startDir = root
	}

	// scopes marked accepting: false are closed to new tasks; walk up to
	// the nearest accepting ancestor scope instead (pin #12)
	root, skipped, err := config.FindAcceptingRootFrom(startDir)
	if err != nil {
		return err
	}
	for _, closed := range skipped {
		fmt.Printf("Scope %s is closed to new tasks (accepting: false); walking up.\n", closed)
	}

	if err := checkMinPin(root); err != nil {
		return err
	}
	return withProjectWriteLock(root, func() error {
		if targetPath == "" && len(skipped) == 0 {
			return createTaskFromArgsInDir(remaining, flags)
		}
		return withWorkingDir(root, func() error {
			return createTaskFromArgsInDir(remaining, flags)
		})
	})
}

func createTaskFromArgsInDir(args []string, flags createFlags) error {
	newTask, err := createTaskInCwd(args, flags)
	if err != nil {
		return err
	}
	// "Created task N: path" is parsed all over: by the MCP server, the
	// bridge, and scripts in other repos, most with a regex and at least one
	// by taking the last line of stdout. So its shape never changes and it
	// stays the last line; anything added goes above it.
	if newTask.Warning != "" {
		fmt.Fprintln(os.Stderr, newTask.Warning)
	}
	if newTask.Key != "" {
		fmt.Printf("Key: %s\n", newTask.Key)
	}
	if root, err := punchlistRoot(); err == nil {
		if _, sharing := sharingScope(root); sharing {
			fmt.Printf("Visibility: %s\n", visibilityOf(root, newTask.Path))
		}
	}
	fmt.Printf("Created task %d: %s\n", newTask.ID, newTask.Path)
	return nil
}

// createTaskInCwd is the print-free creation core shared by the CLI and the
// browse TUI (which cannot write to stdout mid-render). Callers must already
// hold the project write lock.
func createTaskInCwd(args []string, flags createFlags) (*task.Task, error) {
	if len(args) == 0 {
		return nil, fmt.Errorf("missing title")
	}
	// The caller holds the lock, so the disk cannot change under us from
	// here: drop anything remembered from before the lock. A long-lived
	// process (pin browse) otherwise numbers from an index another pin has
	// since added to, and hands out a number that is taken.
	resetKeyScanCache()

	var (
		state task.State
		mods  []string
	)

	cfg, err := config.LoadConfig()
	if err != nil {
		return nil, fmt.Errorf("error loading config: %w", err)
	}
	stateCatalog, err := config.BuildStateCatalog(cfg)
	if err != nil {
		return nil, fmt.Errorf("error loading state config: %w", err)
	}

	// parse optional leading state
	if canonical, ok := stateCatalog.Resolve(args[0]); ok {
		state = task.State(canonical)
		args = args[1:]
	} else if isUpperStateToken(args[0]) {
		state = task.State(stateCatalog.Canonicalize(args[0]))
		args = args[1:]
	} else {
		state = task.StateTodo
	}

	// split title from modifiers
	title, mods, err := splitTitleAndModifiers(args)
	if err != nil {
		return nil, err
	}

	// parse modifiers into options
	opts, err := parseCreateModifiers(mods)
	if err != nil {
		return nil, err
	}

	if strings.TrimSpace(opts.state) != "" {
		state = task.State(stateCatalog.Canonicalize(opts.state))
	}
	// a ticket filed closed says how it ended, by the same rule as closing one
	switch role := stateRole(stateCatalog, state); {
	case opts.resolution != "" && role != "DONE" && role != "NOTDO":
		return nil, fmt.Errorf("as:%s says how a ticket ended, so it goes with done or notdo", opts.resolution)
	case opts.resolution != "" && task.ResolutionIsDone(opts.resolution) != (role == "DONE"):
		return nil, fmt.Errorf("as:%s does not fit a ticket filed as %s", opts.resolution, state)
	case opts.resolution != "" && stateResolution(stateCatalog, state) != "" && stateResolution(stateCatalog, state) != opts.resolution:
		return nil, fmt.Errorf("%s records %s by itself; leave as: off", state, stateResolution(stateCatalog, state))
	case role == "NOTDO" && opts.resolution == "" && stateResolution(stateCatalog, state) == "" && resolutionRequired():
		return nil, fmt.Errorf("say why it is not being done: add as:REASON, one of %s", strings.Join(task.ResolutionsFor(false), ", "))
	}

	fullTitle := title
	title = truncateWithEllipsis(fullTitle, titleMaxLenFromConfig(cfg))

	tasksPath, err := tasksDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(tasksPath, 0755); err != nil {
		return nil, fmt.Errorf("error creating tasks directory: %w", err)
	}

	// next_id is a CACHE, not the authority — the ids on disk are.
	//
	// When a .punchlist is shared between machines (Syncthing, a network
	// share, a restored backup), config.yaml is a single contended counter:
	// two hosts allocate from divergent views of it, the file conflicts, and
	// both hand out the same id. Observed in the wild in notebook/forge/ —
	// config.yaml at next_id 13 beside a sync-conflict copy at 12, with ids
	// 10 and 11 each claimed by two tasks and one filename mangled into
	// "011-010-<slug>.md". `pin doctor` already NAMES this (next_id_drift,
	// "future id collision") but only after the damage; taking the floor from
	// disk prevents it instead, and lets a diverged store self-heal on the
	// next create.
	id := cfg.NextID
	if floor := maxOnDiskID(tasksPath) + 1; floor > id {
		id = floor
	}

	// where the ticket is born: tasks/, or tasks/private in a sharing scope
	scopeRoot := filepath.Dir(tasksPath)
	visibility, err := newTaskVisibility(scopeRoot, flags)
	if err != nil {
		return nil, err
	}
	targetDir := tasksPath
	if visibility == visibilityPrivate {
		targetDir = privateTasksDir(scopeRoot)
		if err := os.MkdirAll(targetDir, 0755); err != nil {
			return nil, fmt.Errorf("error creating private tasks directory: %w", err)
		}
	}

	if visibility == visibilityShared {
		if _, sharing := sharingScope(scopeRoot); sharing {
			for _, dep := range opts.depends {
				if depPath, err := findTaskFile(dep); err == nil && isPrivatePath(scopeRoot, depPath) {
					return nil, fmt.Errorf("a shared ticket cannot depend on private ticket %d; create it with --private, or share %d first", dep, dep)
				}
			}
		}
	}

	// where it came from (pin #63): resolved before anything is written
	from := ""
	if strings.TrimSpace(opts.from) != "" {
		if from, err = resolveFromRef(opts.from); err != nil {
			return nil, err
		}
	}

	// triage (pin #63): a ticket that would travel, made by someone who is
	// not a maintainer, waits as PROPOSED
	held := false
	if visibility == visibilityShared && openState(state) && triageHolds(scopeRoot) {
		state, held = proposedState(), true
	}

	// identity: a key when the scope mints them, and with local numbers the
	// key also names the file and the number comes from this checkout's index
	localNumbers := localNumbersOn(scopeRoot)
	key := ""
	if localNumbers || keysEnabled(scopeRoot) {
		key, err = mintKey(tasksPath)
		if err != nil {
			return nil, err
		}
	}
	if localNumbers {
		id = nextLocalNumber(scopeRoot)
	}

	// build file path
	// the file name is made from the title, and a path is printed, logged and
	// passed around far more freely than a ticket's text: what the scan flags
	// in a title is left out of the name (pin #68)
	slug := slugify(redactSecrets(title))
	idWidth := idWidthFromConfig(cfg)
	filename := fmt.Sprintf("%0*d-%s.md", idWidth, id, slug)
	if localNumbers {
		filename = fmt.Sprintf("%s-%s.md", key, slug)
	}
	filePath := filepath.Join(targetDir, filename)

	// dependencies are written by key where the task depended on has one and
	// this scope shares by key; a number typed here is this checkout's own
	// and would mean nothing, or something else, in another clone
	depNumbers, depKeys := opts.depends, []string(nil)
	if localNumbers {
		depNumbers = nil
		for _, dep := range opts.depends {
			depPath, findErr := findTaskFile(dep)
			if findErr != nil {
				return nil, fmt.Errorf("depends:%d: %w", dep, findErr)
			}
			depKey, depID, _, _ := readIdentity(depPath)
			switch {
			case depKey != "":
				depKeys = append(depKeys, depKey)
			case depID != 0:
				depNumbers = append(depNumbers, depID) // an older task with a shared number and no key yet
			}
		}
	}

	// assemble the task object
	newTask := &task.Task{
		ID:            id,
		Key:           key,
		LocalNumber:   localNumbers,
		Title:         title,
		State:         state,
		Priority:      opts.priority,
		Milestone:     opts.milestone,
		Component:     opts.component,
		Tags:          opts.tags,
		CreatedAt:     time.Now(),
		UpdatedAt:     time.Now(),
		Due:           opts.due,
		DependsOn:     depNumbers,
		DependsOnKeys: depKeys,
		DepNumbers:    opts.depends,
		From:          from,
		Path:          filePath,
		Originator:    currentActor(),
	}
	// a ticket filed into an owned component goes to its owner
	if owner := componentOwner(opts.component); owner != "" {
		newTask.Assignee = owner
	}
	// a ticket filed already done records finished work: it ended as changed
	if stateRoleOf(state) == "DONE" {
		newTask.Resolution = task.ResolutionChanged
	}
	if r := stateResolutionOf(state); r != "" {
		newTask.Resolution = r
	}
	if opts.resolution != "" {
		newTask.Resolution = opts.resolution
	}
	// a default h1 body; --ticket seeds the Problem/Approach/Acceptance scaffold,
	// and the fill flags (--problem/--approach/--acceptance/--body-file) author it
	body, err := composeTaskBody(fullTitle, flags)
	if err != nil {
		return nil, err
	}
	newTask.Body = body
	addLog(newTask, "Created task")
	if newTask.State == task.StateBegun {
		claimTask(newTask) // born in progress: whoever made it is on it
	}

	// a credential in the title or body (pin #68): refused when the ticket
	// would travel with the repo, before anything is written or numbered
	warning, err := secretVerdict(newTask, filePath, true)
	if err != nil {
		return nil, err
	}
	newTask.Warning = warning
	if held {
		if newTask.Warning != "" {
			newTask.Warning += "\n"
		}
		newTask.Warning += "Note: created as PROPOSED: " + proposedNote
	}

	if err := newTask.Write(filePath); err != nil {
		return nil, fmt.Errorf("error writing task file: %w", err)
	}

	if localNumbers {
		// the number is this checkout's: record it in the local index and
		// leave config.yaml alone. A counter in a tracked file is the one
		// thing every create touched, so it conflicted between clones.
		if err := recordLocalNumber(scopeRoot, id, key); err != nil {
			return nil, fmt.Errorf("error recording the local number: %w", err)
		}
		return newTask, nil
	}

	// advance past the id we actually used, not merely past the cached one —
	// otherwise a store that healed forward would re-issue the same id next time
	cfg.NextID = id + 1
	if err := config.SaveConfig(cfg); err != nil {
		return nil, fmt.Errorf("error saving config: %w", err)
	}

	return newTask, nil
}

// maxOnDiskID reports the highest task id visible on disk, read from filename
// prefixes rather than parsed frontmatter: one readdir per directory, no file
// reads, so it stays cheap on the create path even for a 500-task scope. pin
// writes the id into the filename itself, so the prefix is a sound floor.
//
// .trash is included deliberately. A deleted task keeps its id, and reissuing
// it would collide the moment that file is restored or inspected.
func maxOnDiskID(tasksPath string) int {
	max := 0
	// Subfolders count: by-id lookup walks them, and tasks/private holds
	// tickets that share this scope's numbers (pin #57). A flat readdir here
	// reissued an id that a subfolder already held.
	scan := func(dir string) {
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // absent or unreadable: contributes no floor
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".md") {
				return nil
			}
			if n := leadingTaskID(d.Name()); n > max {
				max = n
			}
			return nil
		})
	}
	scan(tasksPath)
	if trash, err := trashDir(); err == nil {
		scan(trash)
	}
	return max
}

// leadingTaskID pulls the id off a "<id>-<slug>.md" filename, 0 if absent.
// Stops at the first non-digit, so "011-010-keep-media-title.md" reads 11 —
// the id pin assigned — not the 010 embedded in the mangled slug.
func leadingTaskID(name string) int {
	n := 0
	digits := 0
	for _, r := range name {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
		digits++
		if digits > 9 { // absurd prefix; not an id
			return 0
		}
	}
	if digits == 0 {
		return 0
	}
	return n
}

// choose a safe id width from config or defaults
func idWidthFromConfig(cfg *config.Config) int {
	if cfg == nil || cfg.IDWidth <= 0 {
		return config.DefaultIDWidth()
	}
	return cfg.IDWidth
}

// parse modifier tokens into options
func parseCreateModifiers(args []string) (createOptions, error) {
	opts := createOptions{}
	for _, arg := range args {
		parts := strings.SplitN(arg, ":", 2)
		if len(parts) != 2 {
			return opts, fmt.Errorf("invalid modifier: %s", arg)
		}
		key := strings.TrimSpace(parts[0])
		normKey, ok := normalizeModifierKey(key)
		if !ok {
			return opts, fmt.Errorf("unknown modifier: %s", key)
		}
		value := strings.TrimSpace(parts[1])

		switch normKey {
		case "component":
			name, err := cleanComponent(value)
			if err != nil {
				return opts, err
			}
			opts.component = name
		case "milestone":
			name, err := cleanMilestone(value)
			if err != nil {
				return opts, err
			}
			opts.milestone = name
		case "pri":
			priority, err := task.ParsePriority(value)
			if err != nil {
				return opts, err
			}
			opts.priority = priority
		case "due":
			parsed, err := parseDue(value)
			if err != nil {
				return opts, err
			}
			opts.due = parsed
		case "tags":
			opts.tags = parseTags(value)
		case "state":
			opts.state = value
		case "depends":
			deps, depErr := parseDependsList(value)
			if depErr != nil {
				return opts, depErr
			}
			opts.depends = deps
		case "from":
			opts.from = value
		case "as":
			if opts.resolution != "" {
				return opts, fmt.Errorf("give one reason, not two (as:%s and as:%s)", opts.resolution, value)
			}
			r, err := task.ParseResolution(value)
			if err != nil {
				return opts, err
			}
			opts.resolution = r
		default:
			return opts, fmt.Errorf("unknown modifier: %s", key)
		}
	}

	return opts, nil
}

// split args into a title and key:value modifiers
func splitTitleAndModifiers(args []string) (string, []string, error) {
	if len(args) == 0 {
		return "", nil, fmt.Errorf("missing title")
	}

	var titleParts []string
	var mods []string
	foundTitle := false

	for i := 0; i < len(args); i++ {
		key, value, ok, inline := parseModifierToken(args[i])
		if ok {
			if inline && value != "" {
				mods = append(mods, fmt.Sprintf("%s:%s", key, value))
				continue
			}

			if i+1 >= len(args) {
				return "", nil, fmt.Errorf("missing value for %s", key)
			}

			j := i + 1
			valueParts := []string{}
			for j < len(args) {
				if k, v, ok, inline := parseModifierToken(args[j]); ok {
					if inline && v == "" {
						break
					}
					if k != "" {
						break
					}
				}
				valueParts = append(valueParts, args[j])
				j++
			}

			if len(valueParts) == 0 {
				return "", nil, fmt.Errorf("missing value for %s", key)
			}
			mods = append(mods, fmt.Sprintf("%s:%s", key, strings.Join(valueParts, " ")))
			i = j - 1
			continue
		}

		if foundTitle {
			return "", nil, fmt.Errorf("title must be quoted")
		}
		titleParts = append(titleParts, args[i])
		foundTitle = true
	}

	title := strings.TrimSpace(strings.Join(titleParts, " "))
	if title == "" {
		return "", nil, fmt.Errorf("missing title")
	}
	return title, mods, nil
}

// parse modifier tokens in key:value or key value form
func parseModifierToken(token string) (key, value string, ok bool, inline bool) {
	parts := strings.SplitN(token, ":", 2)
	if len(parts) == 2 {
		norm, ok := normalizeModifierKey(parts[0])
		if ok {
			return norm, strings.TrimSpace(parts[1]), true, true
		}
	}

	if norm, ok := normalizeModifierKey(token); ok {
		return norm, "", true, false
	}

	return "", "", false, false
}

// normalize modifier keys to canonical names
func normalizeModifierKey(key string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "pri", "priority":
		return "pri", true
	case "due", "by":
		return "due", true
	case "tags", "tag":
		return "tags", true
	case "state":
		return "state", true
	case "depends", "deps", "depends_on":
		return "depends", true
	case "from":
		return "from", true
	case "ms", "milestone":
		return "milestone", true
	case "comp", "component":
		return "component", true
	case "as", "resolution":
		return "as", true
	default:
		return "", false
	}
}

// parse tag lists in {a,b,c} format
func parseTags(value string) []string {
	trimmed := strings.TrimSpace(value)
	trimmed = strings.TrimPrefix(trimmed, "{")
	trimmed = strings.TrimSuffix(trimmed, "}")
	if trimmed == "" {
		return nil
	}
	parts := strings.Split(trimmed, ",")
	tags := make([]string, 0, len(parts))
	for _, part := range parts {
		tag := strings.TrimSpace(part)
		if tag == "" {
			continue
		}
		tags = append(tags, tag)
	}
	return tags
}

func isUpperStateToken(token string) bool {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" {
		return false
	}
	hasLetter := false
	for _, r := range trimmed {
		if r >= 'a' && r <= 'z' {
			return false
		}
		if r >= 'A' && r <= 'Z' {
			hasLetter = true
		}
	}
	return hasLetter && trimmed == strings.ToUpper(trimmed)
}

// parse due dates in natural and structured formats
func parseDue(value string) (*time.Time, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil, fmt.Errorf("invalid due date: %s", value)
	}

	// try natural language shortcuts first
	now := time.Now()
	if parsed, ok := parseDueNatural(trimmed, now); ok {
		return &parsed, nil
	}

	// parse date-only formats at noon local time
	loc := now.Location()
	dateOnlyLayouts := []string{
		"2006-01-02",
	}
	for _, layout := range dateOnlyLayouts {
		parsed, err := time.ParseInLocation(layout, trimmed, loc)
		if err == nil {
			noon := time.Date(parsed.Year(), parsed.Month(), parsed.Day(), 12, 0, 0, 0, loc)
			return &noon, nil
		}
	}

	// parse date-time formats with local time zone
	dateTimeLayouts := []string{
		"2006-01-02T15:04",
		"2006-01-02T15:04:05",
	}
	for _, layout := range dateTimeLayouts {
		parsed, err := time.ParseInLocation(layout, trimmed, loc)
		if err == nil {
			return &parsed, nil
		}
	}

	// fall back to rfc3339
	if parsed, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return &parsed, nil
	}

	return nil, fmt.Errorf("invalid due date: %s", value)
}

// parse a small set of natural date tokens
func parseDueNatural(input string, now time.Time) (time.Time, bool) {
	normalized := strings.ToLower(strings.TrimSpace(input))
	if normalized == "" {
		return time.Time{}, false
	}

	if normalized == "today" {
		return dateAtNoon(now, 0), true
	}
	if normalized == "tomorrow" {
		return dateAtNoon(now, 1), true
	}

	fields := strings.Fields(normalized)
	if len(fields) == 2 && fields[0] == "next" {
		if weekday, ok := parseWeekday(fields[1]); ok {
			return nextWeekdayAtNoon(now, weekday, true), true
		}
	}
	if len(fields) == 1 {
		if weekday, ok := parseWeekday(fields[0]); ok {
			return nextWeekdayAtNoon(now, weekday, false), true
		}
	}

	return time.Time{}, false
}

// map weekday strings to time.Weekday
func parseWeekday(input string) (time.Weekday, bool) {
	switch input {
	case "sun", "sunday":
		return time.Sunday, true
	case "mon", "monday":
		return time.Monday, true
	case "tue", "tues", "tuesday":
		return time.Tuesday, true
	case "wed", "weds", "wednesday":
		return time.Wednesday, true
	case "thu", "thur", "thurs", "thursday":
		return time.Thursday, true
	case "fri", "friday":
		return time.Friday, true
	case "sat", "saturday":
		return time.Saturday, true
	default:
		return time.Sunday, false
	}
}

// compute the next matching weekday at noon
func nextWeekdayAtNoon(now time.Time, weekday time.Weekday, forceNextWeek bool) time.Time {
	daysAhead := (int(weekday) - int(now.Weekday()) + 7) % 7
	if forceNextWeek && daysAhead == 0 {
		daysAhead = 7
	}
	return dateAtNoon(now, daysAhead)
}

// normalize a date to noon local time
func dateAtNoon(now time.Time, addDays int) time.Time {
	target := now.AddDate(0, 0, addDays)
	return time.Date(target.Year(), target.Month(), target.Day(), 12, 0, 0, 0, target.Location())
}

// parse comma-separated int lists like "1,2,3" or "{1,2,3}"
func parseDependsList(value string) ([]int, error) {
	trimmed := strings.TrimSpace(value)
	trimmed = strings.TrimPrefix(trimmed, "{")
	trimmed = strings.TrimSuffix(trimmed, "}")
	if trimmed == "" {
		return nil, nil
	}
	parts := strings.Split(trimmed, ",")
	ids := make([]int, 0, len(parts))
	for _, part := range parts {
		token := strings.TrimSpace(part)
		if token == "" {
			continue
		}
		// a number or a full key. An entry that is neither used to be
		// dropped without a word, leaving a task with fewer dependencies
		// than its author asked for.
		id, err := resolveTaskRefExact(token)
		if err != nil {
			return nil, fmt.Errorf("depends: %w", err)
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	return ids, nil
}

var slugifyRegex = regexp.MustCompile("[^a-z0-9]+")

// generate a filename-safe slug
func slugify(s string) string {
	s = strings.ToLower(s)
	s = slugifyRegex.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	return s
}
