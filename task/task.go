package task

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// state represents the canonical task state values
type State string

const (
	StateTodo    State = "TODO"
	StateBegun   State = "BEGUN"
	StateNotDo   State = "NOTDO"
	StateDefer   State = "DEFER"
	StateDone    State = "DONE"
	StateBlock   State = "BLOCK"
	StateConfirm State = "CONFIRM"
	// StateProposed is a ticket nobody has accepted yet (pin #63): opened by
	// someone who does not triage the scope, waiting for someone who does.
	StateProposed State = "PROPOSED"
)

// parse a state token into a canonical state
func ParseState(input string) (State, bool) {
	switch strings.ToUpper(strings.TrimSpace(input)) {
	case string(StateTodo):
		return StateTodo, true
	case string(StateBegun):
		return StateBegun, true
	case string(StateNotDo):
		return StateNotDo, true
	case string(StateDefer):
		return StateDefer, true
	case string(StateDone):
		return StateDone, true
	case string(StateBlock):
		return StateBlock, true
	case string(StateConfirm):
		return StateConfirm, true
	case string(StateProposed), "PROPOSE":
		return StateProposed, true
	case "FOLLOWUP", "FOLLOW-UP", "REVIEW":
		return StateConfirm, true
	case "WAITING":
		return StateBlock, true
	default:
		return "", false
	}
}

// task is the canonical in-memory representation
type Task struct {
	// ID is the number people type. In a file named NNN-slug.md it is stored
	// in the frontmatter and shared. In a file named <key>-slug.md it is not
	// in the file at all: each checkout assigns its own (LocalNumber is then
	// true) and Write leaves it out (pin #58).
	ID int `yaml:"id,omitempty" json:"id"`
	// Key is the task's shared identity: immutable, minted at birth, and the
	// name other contributors use (pin #56). The integer ID is a local handle.
	Key string `yaml:"key,omitempty" json:"key,omitempty"`
	// LegacyID is the shared number this task had before its scope moved to
	// keys (pin #59). It is committed, so every checkout seeds its local
	// number from it and "pin 93" in old commits and notes still answers.
	LegacyID int    `yaml:"legacy_id,omitempty" json:"legacy_id,omitempty"`
	Title    string `yaml:"title" json:"title"`
	State    State  `yaml:"state" json:"state"`
	// Resolution says how a closed task ended (task/resolution.go). Empty on
	// an open task, and on one closed before pin recorded it.
	Resolution string `yaml:"resolution,omitempty" json:"resolution,omitempty"`
	// DuplicateOf names the original of a task closed as a duplicate: its
	// key, or its number where it has no key.
	DuplicateOf string `yaml:"duplicate_of,omitempty" json:"duplicate_of,omitempty"`
	// Milestone is a target many tasks share: a version, a date, an event.
	Milestone string `yaml:"milestone,omitempty" json:"milestone,omitempty"`
	// Component says whose area the task is in, as a path: forge/kernel.
	Component string `yaml:"component,omitempty" json:"component,omitempty"`
	Priority  int    `yaml:"priority,omitempty" json:"priority,omitempty"`
	// Assignee is who has claimed the task (pin #61): an actor, as on a log
	// line. It is advisory: it says who is on it, it does not lock anything.
	Assignee string `yaml:"assignee,omitempty" json:"assignee,omitempty"`
	// Originator is who filed the task: an actor, set once at creation. The
	// assignee does the work; the originator is who it goes back to in VERIFY.
	Originator string `yaml:"originator,omitempty" json:"originator,omitempty"`
	// From is the ticket being worked when this one was found (pin #63): its
	// key, or its shared number where the scope has no keys. Set at creation
	// and never changed.
	From         string     `yaml:"from,omitempty" json:"from,omitempty"`
	Due          *time.Time `yaml:"due,omitempty" json:"due,omitempty"`
	Tags         []string   `yaml:"tags,omitempty" json:"tags,omitempty"`
	CreatedAt    time.Time  `yaml:"created_at" json:"created_at"`
	UpdatedAt    time.Time  `yaml:"updated_at" json:"updated_at"`
	StartedAt    *time.Time `yaml:"started_at,omitempty" json:"started_at,omitempty"`
	CompletedAt  *time.Time `yaml:"completed_at,omitempty" json:"completed_at,omitempty"`
	ExternalRefs []string   `yaml:"external_refs,omitempty" json:"external_refs,omitempty"`
	// DependsOn holds dependencies written as shared numbers (tasks that have
	// one). DependsOnKeys holds dependencies written as keys. A reader wants
	// DepNumbers: every dependency as a number in this checkout. Parse fills
	// it from DependsOn; the CLI adds the key ones when it loads a task, with
	// -1 standing for a key that names no task here.
	DependsOn     []int    `yaml:"depends_on,omitempty" json:"-"`
	DependsOnKeys []string `yaml:"depends_on_keys,omitempty" json:"depends_on_keys,omitempty"`
	DepNumbers    []int    `yaml:"-" json:"depends_on,omitempty"`
	// LocalNumber marks an ID that came from this checkout's index, not from
	// the file. Write must not put it in the file.
	LocalNumber bool `yaml:"-" json:"-"`
	// ScanAllow lists credential-scan hits a person looked at and let through
	// (pin #66), as rule:fingerprint. It rides in the ticket so the commit
	// guard, which sees only the staged blob, honours the same decision.
	ScanAllow []string               `yaml:"scan_allow,omitempty" json:"scan_allow,omitempty"`
	Meta      map[string]interface{} `yaml:"meta,omitempty" json:"meta,omitempty"`
	Path      string                 `yaml:"-" json:"path"`
	Body      string                 `yaml:"-" json:"body,omitempty"`
	// Extra holds frontmatter fields this binary does not know. Write puts
	// them back, so a newer pin's fields survive a rewrite by this one. pin
	// 1.3.10 and earlier dropped unknown fields on every mutation, which is
	// why key minting is gated per scope (config keys: true).
	Extra map[string]interface{} `yaml:",inline" json:"-"`
	// ParsedLeniently marks a task whose frontmatter is not valid YAML and
	// was read by the line-based fallback, which cannot see block lists or
	// nested values. A rewrite of such a task drops them.
	ParsedLeniently bool `yaml:"-" json:"-"`
	// Warning is something the command that just built this task should say on
	// stderr; never written to the file.
	Warning string `yaml:"-" json:"-"`
}

// frontmatterSeparator defines yaml delimiters
const frontmatterSeparator = "---"

// parse reads a task file into a Task struct
func Parse(filePath string) (*Task, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to open task file: %w", err)
	}
	return ParseBytes(data, filePath)
}

// ParseBytes reads a task from its text. filePath is recorded as the task's
// path and is not opened: a caller that holds a version of a ticket that is
// not on disk (a git index stage, one side of a merge) parses it this way.
func ParseBytes(data []byte, filePath string) (*Task, error) {
	var yamlContent, bodyContent strings.Builder
	inFrontmatter := false
	frontmatterClosed := false

	text := string(data)
	lines := strings.Split(text, "\n")
	if strings.HasSuffix(text, "\n") {
		lines = lines[:len(lines)-1] // the final newline ends a line; it does not start one
	}
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}

	rest := lines
	if len(lines) > 0 {
		// check for initial separator
		if lines[0] == frontmatterSeparator {
			inFrontmatter = true
		} else {
			// no frontmatter, treat entire file as body
			bodyContent.WriteString(lines[0] + "\n")
		}
		rest = lines[1:]
	}

	for _, line := range rest {
		if inFrontmatter && line == frontmatterSeparator {
			inFrontmatter = false
			frontmatterClosed = true
			continue
		}

		if inFrontmatter {
			yamlContent.WriteString(line + "\n")
		} else if frontmatterClosed {
			bodyContent.WriteString(line + "\n")
		}
	}

	var task Task
	if err := yaml.Unmarshal([]byte(yamlContent.String()), &task); err != nil {
		recovered := false
		if normalized, changed := normalizeFrontmatterTimestamps(yamlContent.String()); changed {
			var normalizedTask Task
			if retryErr := yaml.Unmarshal([]byte(normalized), &normalizedTask); retryErr == nil {
				task = normalizedTask
				recovered = true
			}
		}
		if !recovered {
			fallbackTask, fallbackErr := parseFrontmatterLenient(yamlContent.String())
			if fallbackErr != nil {
				return nil, fmt.Errorf("failed to unmarshal frontmatter: %w", err)
			}
			task = *fallbackTask
			task.ParsedLeniently = true
		}
	}

	task.Path = filePath
	task.Body = strings.TrimSpace(bodyContent.String())
	task.DepNumbers = append([]int(nil), task.DependsOn...)
	// A task named by key has no id line at all. That, not a zero, is what
	// marks its number as the checkout's own: `id: 0` is a real (if odd)
	// shared number and must be written back as it was.
	task.LocalNumber = task.Key != "" && !hasTopLevelField(yamlContent.String(), "id")

	return &task, nil
}

func parseFrontmatterLenient(frontmatter string) (*Task, error) {
	var task Task
	var hasID, hasTitle, hasState, hasCreated, hasUpdated bool

	lines := strings.Split(frontmatter, "\n")
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}

		idx := strings.Index(line, ":")
		if idx == -1 {
			continue
		}

		key := strings.TrimSpace(line[:idx])
		value := strings.TrimSpace(line[idx+1:])
		if value == "" {
			continue
		}

		value = trimOuterQuotes(value)
		switch key {
		case "id":
			id, err := strconv.Atoi(value)
			if err == nil {
				task.ID = id
				hasID = true
			}
		case "title":
			task.Title = value
			hasTitle = true
		case "state":
			trimmed := strings.TrimSpace(value)
			if trimmed != "" {
				task.State = State(trimmed)
				hasState = true
			}
		case "key":
			task.Key = trimOuterQuotes(value)
		case "assignee":
			task.Assignee = value
		case "originator":
			task.Originator = trimOuterQuotes(value)
		case "resolution":
			task.Resolution = trimOuterQuotes(value)
		case "duplicate_of":
			task.DuplicateOf = trimOuterQuotes(value)
		case "milestone":
			task.Milestone = trimOuterQuotes(value)
		case "component":
			task.Component = trimOuterQuotes(value)
		case "from":
			task.From = trimOuterQuotes(value)
		case "legacy_id":
			if n, err := strconv.Atoi(value); err == nil {
				task.LegacyID = n
			}
		case "scan_allow":
			task.ScanAllow = parseInlineList(value)
		case "priority":
			if priority, err := strconv.Atoi(value); err == nil {
				task.Priority = priority
			}
		case "due":
			if parsed, ok := parseTimestamp(value); ok {
				task.Due = &parsed
			}
		case "tags":
			task.Tags = parseInlineList(value)
		case "created_at":
			if parsed, ok := parseTimestamp(value); ok {
				task.CreatedAt = parsed
				hasCreated = true
			}
		case "updated_at":
			if parsed, ok := parseTimestamp(value); ok {
				task.UpdatedAt = parsed
				hasUpdated = true
			}
		case "started_at":
			if parsed, ok := parseTimestamp(value); ok {
				task.StartedAt = &parsed
			}
		case "completed_at":
			if parsed, ok := parseTimestamp(value); ok {
				task.CompletedAt = &parsed
			}
		case "external_refs":
			task.ExternalRefs = parseInlineList(value)
		case "depends_on":
			task.DependsOn = parseInlineIntList(value)
		case "depends_on_keys":
			task.DependsOnKeys = parseInlineList(value)
		default:
			// A field this pin does not know. Keep it if it is a top-level
			// scalar, so a rewrite through this fallback does not drop what
			// a newer pin wrote. Nested values (meta, lists) are beyond this
			// line-based reader, as they always were.
			if rawLine == strings.TrimLeft(rawLine, " \t") && !knownFrontmatterKey(key) && !strings.HasPrefix(key, "-") {
				if task.Extra == nil {
					task.Extra = map[string]interface{}{}
				}
				task.Extra[key] = value
			}
		}
	}

	// a key-named task carries no id: its key is its identity
	if (!hasID && task.Key == "") || !hasTitle || !hasState || !hasCreated || !hasUpdated {
		return nil, fmt.Errorf("missing required frontmatter fields")
	}

	return &task, nil
}

func trimOuterQuotes(value string) string {
	if len(value) < 2 {
		return value
	}
	first := value[0]
	last := value[len(value)-1]
	if (first == '"' && last == '"') || (first == '\'' && last == '\'') {
		return value[1 : len(value)-1]
	}
	return value
}

func parseInlineList(value string) []string {
	clean := strings.TrimSpace(value)
	if clean == "" || clean == "-" || clean == "[]" {
		return nil
	}

	if strings.HasPrefix(clean, "[") && strings.HasSuffix(clean, "]") {
		inner := strings.TrimSpace(clean[1 : len(clean)-1])
		if inner == "" {
			return nil
		}
		parts := strings.Split(inner, ",")
		out := make([]string, 0, len(parts))
		for _, part := range parts {
			item := strings.TrimSpace(part)
			item = trimOuterQuotes(item)
			if item != "" {
				out = append(out, item)
			}
		}
		return out
	}

	clean = trimOuterQuotes(clean)
	if clean == "" || clean == "-" {
		return nil
	}

	return []string{clean}
}

func parseInlineIntList(value string) []int {
	clean := strings.TrimSpace(value)
	if clean == "" || clean == "[]" {
		return nil
	}
	if strings.HasPrefix(clean, "[") && strings.HasSuffix(clean, "]") {
		clean = strings.TrimSpace(clean[1 : len(clean)-1])
	}
	if clean == "" {
		return nil
	}
	parts := strings.Split(clean, ",")
	out := make([]int, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := strconv.Atoi(part)
		if err == nil {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// tolerant fallback layouts for timestamps written by non-pin writers
// (e.g. the 2026-03-era space-separated formats). Layouts marked local
// carry no zone information and are parsed in local time.
var tolerantTimestampLayouts = []struct {
	layout string
	local  bool
}{
	{"2006-01-02 15:04:05.999999999 -0700 MST", false}, // Go time.Time.String()
	{"2006-01-02 15:04:05.999999999 -0700", false},
	{"2006-01-02 15:04:05.999999999 -07:00", false},
	{"2006-01-02 15:04:05.999999999Z07:00", false}, // Python str(datetime) and friends
	{"2006-01-02 15:04:05.999999999", true},        // naive, assume local
	{"2006-01-02T15:04:05.999999999", true},        // ISO-T without offset
	{"2006-01-02", true},                           // date only
}

func parseTimestamp(value string) (time.Time, bool) {
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err == nil {
		return parsed, true
	}
	parsed, err = time.Parse(time.RFC3339, value)
	if err == nil {
		return parsed, true
	}
	for _, fallback := range tolerantTimestampLayouts {
		if fallback.local {
			parsed, err = time.ParseInLocation(fallback.layout, value, time.Local)
		} else {
			parsed, err = time.Parse(fallback.layout, value)
		}
		if err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

// timestamp frontmatter keys eligible for tolerant normalization
var timestampFrontmatterKeys = map[string]bool{
	"due":          true,
	"created_at":   true,
	"updated_at":   true,
	"started_at":   true,
	"completed_at": true,
}

// rewrite tolerated non-RFC3339 timestamp values to RFC3339 so the strict
// yaml path (which preserves every other field, including block-style lists)
// can parse the file. Values are normalized to ISO-T on the next write.
func normalizeFrontmatterTimestamps(frontmatter string) (string, bool) {
	lines := strings.Split(frontmatter, "\n")
	changed := false
	for i, line := range lines {
		if line == "" || line[0] == ' ' || line[0] == '\t' || line[0] == '-' {
			continue // timestamp keys only appear at the top level
		}
		idx := strings.Index(line, ":")
		if idx == -1 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		if !timestampFrontmatterKeys[key] {
			continue
		}
		value := trimOuterQuotes(strings.TrimSpace(line[idx+1:]))
		if value == "" {
			continue
		}
		if _, err := time.Parse(time.RFC3339Nano, value); err == nil {
			continue // already strict; leave untouched
		}
		if parsed, ok := parseTimestamp(value); ok {
			lines[i] = key + ": " + parsed.Format(time.RFC3339Nano)
			changed = true
		}
	}
	if !changed {
		return frontmatter, false
	}
	return strings.Join(lines, "\n"), true
}

// write serializes a Task back to disk
func (t *Task) Write(filePath string) error {
	// A ticket file that is a symbolic link points at something pin did not
	// put there. Writing would replace the link with a regular file holding
	// the target's content: in a tracked folder, that publishes whatever the
	// link pointed at.
	if info, statErr := os.Lstat(filePath); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symbolic link; pin does not write through one. Replace it with the file itself, or remove it", filePath)
	}
	data, err := t.Render()
	if err != nil {
		return err
	}
	tmpPath := filePath + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0644); err != nil {
		return fmt.Errorf("failed to write temp file: %w", err)
	}
	return os.Rename(tmpPath, filePath)
}

// Render gives the task's file content: frontmatter, then the body.
func (t *Task) Render() ([]byte, error) {
	var buf bytes.Buffer

	// write frontmatter
	buf.WriteString(frontmatterSeparator + "\n")
	encoder := yaml.NewEncoder(&buf)
	encoder.SetIndent(2)
	onDisk := t
	if t.LocalNumber {
		// the number belongs to this checkout; the shared file never holds it
		shadow := *t
		shadow.ID = 0
		onDisk = &shadow
	} else if t.ID == 0 {
		// omitempty would drop a shared number of zero; id is the first field
		buf.WriteString("id: 0\n")
	}
	if err := encoder.Encode(onDisk); err != nil {
		return nil, fmt.Errorf("failed to encode frontmatter: %w", err)
	}
	buf.WriteString(frontmatterSeparator + "\n")

	// write body
	if t.Body != "" {
		buf.WriteString("\n")
		buf.WriteString(t.Body)
		if !strings.HasSuffix(t.Body, "\n") {
			buf.WriteString("\n")
		}
	}
	return buf.Bytes(), nil
}

// knownFrontmatterKey reports a field the Task struct owns. The lenient
// parser must not copy one into Extra, where it would be written twice.
func knownFrontmatterKey(key string) bool {
	switch key {
	case "id", "key", "legacy_id", "assignee", "originator", "from", "title", "state", "resolution", "duplicate_of", "milestone", "component", "priority", "due", "tags", "created_at", "updated_at",
		"started_at", "completed_at", "external_refs", "depends_on", "depends_on_keys", "meta", "scan_allow":
		return true
	}
	return false
}

// hasTopLevelField reports whether frontmatter has a line "name: ..." at the
// left margin.
func hasTopLevelField(frontmatter, name string) bool {
	for _, line := range strings.Split(frontmatter, "\n") {
		if strings.HasPrefix(line, name+":") {
			return true
		}
	}
	return false
}
