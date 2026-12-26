package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"punchlist/task"
	"strings"
	"time"
)

// AcceptanceItem represents a parsed checkbox from ## Acceptance
type AcceptanceItem struct {
	Text    string `json:"text"`
	Checked bool   `json:"checked"`
	Index   int    `json:"index"`
}

// taskListView is the compact JSON representation for ls and search output
type taskListView struct {
	ID           int        `json:"id"`
	Key          string     `json:"key,omitempty"`
	Title        string     `json:"title"`
	State        task.State `json:"state"`
	Priority     int        `json:"priority,omitempty"`
	Resolution   string     `json:"resolution,omitempty"`
	DuplicateOf  string     `json:"duplicate_of,omitempty"`
	Milestone    string     `json:"milestone,omitempty"`
	Component    string     `json:"component,omitempty"`
	Assignee     string     `json:"assignee,omitempty"`
	Originator   string     `json:"originator,omitempty"`
	LegacyID     int        `json:"legacy_id,omitempty"`
	From         string     `json:"from,omitempty"`
	Due          *time.Time `json:"due,omitempty"`
	Tags         []string   `json:"tags,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
	StartedAt    *time.Time `json:"started_at,omitempty"`
	CompletedAt  *time.Time `json:"completed_at,omitempty"`
	ExternalRefs []string   `json:"external_refs,omitempty"`
	DependsOn    []int      `json:"depends_on,omitempty"`
	// DependsOnKeys are the dependencies written by key; depends_on above gives
	// every dependency as a number in this checkout
	DependsOnKeys []string               `json:"depends_on_keys,omitempty"`
	Meta          map[string]interface{} `json:"meta,omitempty"`
	Path          string                 `json:"path"`
	// Visibility is "private" or "shared" in a sharing scope, absent elsewhere
	Visibility string `json:"visibility,omitempty"`
	// HasPrivateNotes marks a ticket with notes kept off it (pin #67)
	HasPrivateNotes bool `json:"has_private_notes,omitempty"`
}

// taskShowView is the enriched JSON representation for show output
type taskShowView struct {
	task.Task
	Acceptance []AcceptanceItem `json:"acceptance,omitempty"`
	Visibility string           `json:"visibility,omitempty"`
	// PrivateNotes are the notes kept off the ticket (pin #67). They are
	// this machine's; another clone's output does not have them.
	PrivateNotes []string `json:"private_notes,omitempty"`
	// Spawned are the tickets whose from: names this one, as numbers in
	// this checkout (pin #63)
	Spawned []int `json:"spawned,omitempty"`
}

// scopeVisibility returns a lookup from task path to "private"/"shared" for
// the current scope, or nil when the scope does not share.
func scopeVisibility() func(path string) string {
	root, err := punchlistRoot()
	if err != nil {
		return nil
	}
	if _, sharing := sharingScope(root); !sharing {
		return nil
	}
	return func(path string) string { return visibilityOf(root, path) }
}

// marshalTaskList outputs a JSON array of tasks in compact format (no body)
func marshalTaskList(tasks []*task.Task) error {
	return writeJSON(listViews(tasks))
}

// listViews gives tasks their compact JSON form.
func listViews(tasks []*task.Task) []taskListView {
	vis := scopeVisibility()
	noted := map[string]bool{}
	if root, err := punchlistRoot(); err == nil && vis != nil {
		noted = privateNoteKeys(root)
	}
	views := make([]taskListView, len(tasks))
	for i, t := range tasks {
		views[i] = taskListView{
			ID:            t.ID,
			Key:           t.Key,
			Title:         t.Title,
			State:         t.State,
			Priority:      t.Priority,
			Resolution:    t.Resolution,
			DuplicateOf:   t.DuplicateOf,
			Milestone:     t.Milestone,
			Component:     t.Component,
			Assignee:      t.Assignee,
			Originator:    t.Originator,
			LegacyID:      t.LegacyID,
			From:          t.From,
			Due:           t.Due,
			Tags:          t.Tags,
			CreatedAt:     t.CreatedAt,
			UpdatedAt:     t.UpdatedAt,
			StartedAt:     t.StartedAt,
			CompletedAt:   t.CompletedAt,
			ExternalRefs:  t.ExternalRefs,
			DependsOn:     t.DepNumbers,
			DependsOnKeys: t.DependsOnKeys,
			Meta:          t.Meta,
			Path:          t.Path,
		}
		if vis != nil {
			views[i].Visibility = vis(t.Path)
		}
		views[i].HasPrivateNotes = t.Key != "" && noted[strings.ToLower(t.Key)]
	}
	return views
}

// marshalTaskShow outputs a single task with body and acceptance criteria
func marshalTaskShow(t *task.Task, acceptance []AcceptanceItem) error {
	view := taskShowView{
		Task:       *t,
		Acceptance: acceptance,
	}
	if vis := scopeVisibility(); vis != nil {
		view.Visibility = vis(t.Path)
		if root, err := punchlistRoot(); err == nil {
			view.PrivateNotes = readPrivateNotes(root, t.Key)
		}
	}
	if root, err := punchlistRoot(); err == nil {
		for _, s := range spawnedBy(scopeTickets(root), t) {
			view.Spawned = append(view.Spawned, s.ID)
		}
	}
	return writeJSON(view)
}

// writeJSON marshals v to stdout with indentation
func writeJSON(v interface{}) error {
	jsonWritten = true
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(v); err != nil {
		return fmt.Errorf("failed to encode JSON: %w", err)
	}
	return nil
}
