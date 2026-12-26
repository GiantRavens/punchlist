package cmd

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

func TestBrowseSplitShowsListBesideTask(t *testing.T) {
	m := makeBrowseModelWithTasks(60)
	m.width, m.height, m.margin = 120, 20, 12
	m.tasks[30].Title = "a title far too long for the list pane, " + strings.Repeat("長", 80)
	m.cursor = 40

	view := m.View()
	for _, want := range []string{"41 of 60", "> 41 TODO", "task 40", "task 42", "│"} {
		if !strings.Contains(view, want) {
			t.Fatalf("split view is missing %q:\n%s", want, view)
		}
	}
	for _, line := range strings.Split(view, "\n") {
		if w := lipgloss.Width(line); w > m.width {
			t.Fatalf("line is %d cells in a %d column terminal: %q", w, m.width, line)
		}
	}
	if h := lipgloss.Height(view); h > m.height {
		t.Fatalf("view is %d lines in a %d line terminal", h, m.height)
	}
	// the cursor row stays in the list at both ends
	for _, cursor := range []int{0, 59} {
		m.cursor = cursor
		if view := m.View(); !strings.Contains(view, "> ") {
			t.Fatalf("cursor %d is scrolled out of the list:\n%s", cursor, view)
		}
	}
}

func TestBrowseSplitToggleAndNarrowTerminal(t *testing.T) {
	m := makeBrowseModelWithTasks(3)
	m.width, m.height = 120, 20

	m = sendRune(m, 'o')
	if view := m.View(); strings.Contains(view, "1 of 3") {
		t.Fatalf("o did not hide the list:\n%s", view)
	}
	m = sendRune(m, 'o')
	if view := m.View(); !strings.Contains(view, "1 of 3") {
		t.Fatalf("o did not bring the list back:\n%s", view)
	}
	m.width = browseSplitMinWidth - 1
	if view := m.View(); strings.Contains(view, "1 of 3") {
		t.Fatalf("a narrow terminal still got two panes:\n%s", view)
	}
}
