package cmd

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// The overview: the task list beside the task, so the backlog has a shape.
const (
	browseSplitMinWidth = 100 // narrower than this, neither pane is readable
	browseSplitMaxList  = 60
	browseSplitMargin   = 2 // two panes need the width the wide margin spends
	browseSplitDivider  = " │ "
)

// split reports whether the list pane is shown.
func (m model) split() bool {
	return m.width >= browseSplitMinWidth && !m.listHidden && !browsePlainEnabled() && !browseNoWrapEnabled()
}

// viewMargin is the left margin in the current layout.
func (m model) viewMargin() int {
	if m.split() && m.margin > browseSplitMargin {
		return browseSplitMargin
	}
	return m.margin
}

// paneWidths gives the list and detail widths; list is 0 without the split.
func (m model) paneWidths() (list, detail int) {
	total := browseContentWidth(m.width, m.viewMargin())
	if !m.split() {
		return 0, total
	}
	list = total * 2 / 5
	if list > browseSplitMaxList {
		list = browseSplitMaxList
	}
	return list, total - list - lipgloss.Width(browseSplitDivider)
}

// browseListRow is one line of the list pane, exactly width cells wide.
func (m model) browseListRow(i, idWidth, width int) string {
	t := m.tasks[i]
	marker := "  "
	if i == m.cursor {
		marker = "> "
	}
	priority := ""
	if t.Priority > 0 {
		priority = fmt.Sprintf("P%d ", t.Priority)
	}
	row := fmt.Sprintf("%s%*d %-5s %s%s", marker, idWidth, t.ID,
		ansi.Truncate(canonicalizeState(m.stateCatalog, t.State), 5, ""),
		priority, stripControl(strings.Join(strings.Fields(t.Title), " ")))
	row = ansi.Truncate(row, width, "…")
	row += strings.Repeat(" ", max(0, width-lipgloss.Width(row)))
	if i == m.cursor {
		return lipgloss.NewStyle().Reverse(true).Render(row)
	}
	return row
}

// browseList renders the list pane: a position line, then the rows around the
// cursor, which stays in the middle once the list is longer than the pane.
func (m model) browseList(width, height int) []string {
	header := fmt.Sprintf("%d of %d", m.cursor+1, len(m.tasks))
	if m.filter != "" {
		header += fmt.Sprintf(" matching %q", m.filter)
	}
	lines := []string{ansi.Truncate(header, width, "…")}
	rows := height - len(lines)
	first := min(m.cursor-rows/2, len(m.tasks)-rows)
	first = max(first, 0)
	idWidth := 1
	for _, t := range m.tasks {
		idWidth = max(idWidth, len(fmt.Sprint(t.ID)))
	}
	for i := first; i < len(m.tasks) && i < first+rows; i++ {
		lines = append(lines, m.browseListRow(i, idWidth, width))
	}
	return lines
}

// joinPanes sets the list beside the detail, height lines tall.
func joinPanes(list []string, detail string, listWidth, height int) string {
	right := strings.Split(detail, "\n")
	out := make([]string, height)
	for i := range out {
		left, body := "", ""
		if i < len(list) {
			left = list[i]
		}
		if i < len(right) {
			body = right[i]
		}
		left += strings.Repeat(" ", max(0, listWidth-lipgloss.Width(left)))
		out[i] = left + browseSplitDivider + body
	}
	return strings.Join(out, "\n")
}
