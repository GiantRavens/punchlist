package cmd

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"punchlist/config"
	"punchlist/task"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/cobra"
)

var (
	browseMargin = config.DefaultBrowseMargin()
	helpStyle    = lipgloss.NewStyle().Faint(true)
	contentStyle = lipgloss.NewStyle()
)

// browseWheelStep is how many content lines one wheel notch scrolls.
const browseWheelStep = 3

// browseNavKeys are keys the browse TUI claims for navigation and actions.
// A config state hotkey that collides with one of these is shadowed: nav
// wins, and the state hotkey is dropped from the live map and help line.
// (validateHotkey cannot simply reject these — existing configs carry old
// default hotkeys like l:defer and must keep loading.)
var browseNavKeys = map[string]struct{}{
	"h": {}, "j": {}, "k": {}, "l": {},
	"g": {}, "G": {}, "J": {}, "K": {},
	"n": {}, "N": {}, "e": {}, "q": {},
	"/": {}, "o": {}, "tab": {}, "shift+tab": {}, " ": {}, "esc": {},
	"0": {}, "1": {}, "2": {}, "3": {}, "4": {},
	"5": {}, "6": {}, "7": {}, "8": {}, "9": {},
}

type viewMode int

const (
	modeBrowse viewMode = iota
	modeNote
	modeFilter
	modeNew
	modeReason // asking why a ticket is being closed as not to be done
)

type editorFinishedMsg struct {
	err error
}

type model struct {
	pendingState  task.State   // the not-done state a reason is being asked for
	tasks         []*task.Task // visible tasks (filtered view of allTasks)
	allTasks      []*task.Task
	filter        string
	root          string // project root, for write-locked task creation
	cursor        int
	contentScroll int
	width         int
	height        int
	margin        int
	mode          viewMode
	textinput     textinput.Model
	err           error
	stateCatalog  *config.StateCatalog
	stateHotkeys  map[string]string
	stateHelpLine string
	pendingG      bool
	listHidden    bool // the list pane was turned off with o
}

func initialModel(tasks []*task.Task, catalog *config.StateCatalog, root string) model {

	ti := textinput.New()

	ti.CharLimit = 256

	ti.Width = 80

	stateHotkeys := map[string]string{}
	stateHelp := ""
	if catalog != nil {
		stateHotkeys = catalog.HotkeyMap()
		for key := range stateHotkeys {
			if _, reserved := browseNavKeys[key]; reserved {
				delete(stateHotkeys, key)
			}
		}
		stateHelp = buildStateHelpLine(catalog)
	}

	return model{
		tasks:         tasks,
		allTasks:      tasks,
		root:          root,
		cursor:        0,
		margin:        browseMargin,
		mode:          modeBrowse,
		textinput:     ti,
		err:           nil,
		stateCatalog:  catalog,
		stateHotkeys:  stateHotkeys,
		stateHelpLine: stateHelp,
	}
}

func (m model) Init() tea.Cmd {
	return textinput.Blink
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.margin = effectiveBrowseMargin(msg.Width)
		m.textinput.Width = browseContentWidth(msg.Width, m.margin)
		m.contentScroll = m.clampContentScroll(m.contentScroll)
		return m, nil

	case tea.MouseMsg:
		if m.mode == modeBrowse && msg.Action == tea.MouseActionPress {
			switch msg.Button {
			case tea.MouseButtonWheelUp:
				m.contentScroll -= browseWheelStep
				if m.contentScroll < 0 {
					m.contentScroll = 0
				}
			case tea.MouseButtonWheelDown:
				m.contentScroll = m.clampContentScroll(m.contentScroll + browseWheelStep)
			}
		}
		return m, nil

	case tea.KeyMsg:
		switch m.mode {
		case modeBrowse:
			wasPendingG := m.pendingG
			m.pendingG = false
			m.err = nil // any keypress dismisses a shown error
			switch msg.String() {
			case "ctrl+c", "q":
				return m, tea.Quit
			case "g":
				if wasPendingG && len(m.tasks) > 0 {
					m.cursor = 0
					m.contentScroll = 0
				} else {
					m.pendingG = true
				}
			case "G":
				if len(m.tasks) > 0 {
					m.cursor = len(m.tasks) - 1
					m.contentScroll = 0
				}
			case "left", "h", "K":
				if m.cursor > 0 {
					m.cursor--
					m.contentScroll = 0
				}
			case "right", "l", "J", " ":
				if m.cursor < len(m.tasks)-1 {
					m.cursor++
					m.contentScroll = 0
				}
			case "up", "k":
				m.contentScroll--
				if m.contentScroll < 0 {
					m.contentScroll = 0
				}
			case "down", "j":
				m.contentScroll++
				m.contentScroll = m.clampContentScroll(m.contentScroll)
			case "pgup", "ctrl+u":
				m.contentScroll -= browseScrollPage(m.height)
				if m.contentScroll < 0 {
					m.contentScroll = 0
				}
			case "pgdown", "ctrl+d":
				m.contentScroll += browseScrollPage(m.height)
				m.contentScroll = m.clampContentScroll(m.contentScroll)
			case "home":
				m.contentScroll = 0
			case "end":
				m.contentScroll = m.maxContentScroll()
			case "tab":
				if len(m.tasks) > 0 {
					m.cursor = m.nextGroupStart()
					m.contentScroll = 0
				}
			case "shift+tab":
				if len(m.tasks) > 0 {
					m.cursor = m.prevGroupStart()
					m.contentScroll = 0
				}
			case "/":
				m.mode = modeFilter
				m.textinput.Placeholder = "Filter tasks..."
				m.textinput.Focus()
				m.textinput.SetValue(m.filter)
				return m, textinput.Blink
			case "esc":
				if m.filter != "" {
					m.clearFilter()
				}
			case "o":
				m.listHidden = !m.listHidden
				m.contentScroll = 0
			case "n":
				m.mode = modeNew
				m.textinput.Placeholder = "New task title (pin grammar ok: pri:1 tags:{x})..."
				m.textinput.Focus()
				m.textinput.SetValue("")
				return m, textinput.Blink
			case "N":
				if len(m.tasks) == 0 {
					return m, nil
				}
				m.mode = modeNote
				m.textinput.Placeholder = "Your note..."
				m.textinput.Focus()
				m.textinput.SetValue("") // clear previous input
				return m, textinput.Blink
			case "1", "2", "3", "4", "5", "6", "7", "8", "9", "0":
				return applyPriorityChange(m, msg.String())
			case "e":
				if len(m.tasks) == 0 {
					return m, nil
				}
				currentTask := m.tasks[m.cursor]
				editorCommand, editorArgs := resolveEditorCommand()
				if shouldStartInsert(editorCommand) {
					editorArgs = append(editorArgs, "+startinsert")
				}
				if shouldStartGoyo(editorCommand) {
					editorArgs = append(editorArgs, goyoArgs()...)
				}
				editorArgs = append(editorArgs, currentTask.Path)
				cmdExec := exec.Command(editorCommand, editorArgs...)
				return m, tea.ExecProcess(cmdExec, func(err error) tea.Msg {
					return editorFinishedMsg{err: err}
				})
			default:
				key := msg.String()
				stateName, ok := m.stateHotkeys[key]
				if !ok {
					// case-fold: an uppercase letter falls back to its
					// lowercase state hotkey (F -> followup) unless the
					// uppercase form is itself bound above (G, J, K, N)
					if lower := strings.ToLower(key); lower != key {
						stateName, ok = m.stateHotkeys[lower]
					}
				}
				if ok {
					// a not-done close says why, as `pin notdo` does
					if len(m.tasks) > 0 && stateRole(m.stateCatalog, task.State(stateName)) == "NOTDO" &&
						m.tasks[m.cursor].State != task.State(stateName) &&
						stateResolution(m.stateCatalog, task.State(stateName)) == "" && resolutionRequired() {
						m.mode = modeReason
						m.pendingState = task.State(stateName)
						m.textinput.Placeholder = "why: ntbf, dupe, aged-out, behaves-correctly, cannot-reproduce, insufficient, third-party"
						m.textinput.SetValue("")
						m.textinput.Focus()
						return m, textinput.Blink
					}
					return applyStateChange(m, task.State(stateName))
				}
			}
		case modeNote:
			switch msg.String() {
			case "enter":
				noteText := m.textinput.Value()
				if noteText != "" && len(m.tasks) > 0 {
					currentTask := m.tasks[m.cursor]
					if err := mutateBrowseTask(currentTask, func(fresh *task.Task) {
						addNote(fresh, noteText)
					}); err != nil {
						m.err = err
					}
				}
				m.mode = modeBrowse
				m.textinput.Blur()
				return m, nil
			case "esc":
				m.mode = modeBrowse
				m.textinput.Blur()
				return m, nil
			}
		case modeReason:
			switch msg.String() {
			case "enter":
				r, err := task.ParseResolution(m.textinput.Value())
				if err == nil && task.ResolutionIsDone(r) {
					err = fmt.Errorf("%q means the work was done; close it with the done key instead", r)
				}
				if err != nil {
					m.err = err // stay here: the ticket is not closed without a reason
					return m, nil
				}
				m.err = nil
				m.mode = modeBrowse
				m.textinput.Blur()
				return applyClose(m, m.pendingState, r)
			case "esc":
				m.mode = modeBrowse
				m.textinput.Blur()
				return m, nil
			}
		case modeFilter:
			switch msg.String() {
			case "enter":
				m.filter = strings.TrimSpace(m.textinput.Value())
				m.applyFilter()
				m.mode = modeBrowse
				m.textinput.Blur()
				return m, nil
			case "esc":
				m.mode = modeBrowse
				m.textinput.Blur()
				return m, nil
			}
		case modeNew:
			switch msg.String() {
			case "enter":
				title := strings.TrimSpace(m.textinput.Value())
				if title != "" {
					m.createBrowseTask(title)
				}
				m.mode = modeBrowse
				m.textinput.Blur()
				return m, nil
			case "esc":
				m.mode = modeBrowse
				m.textinput.Blur()
				return m, nil
			}
		}
	case editorFinishedMsg:
		if msg.err != nil {
			m.err = msg.err
		}
		return m, nil
	}

	m.textinput, cmd = m.textinput.Update(msg)
	return m, cmd
}

// applyFilter narrows the visible task list to case-insensitive substring
// matches of the filter over title, state, tags, and body.
func (m *model) applyFilter() {
	if m.filter == "" {
		m.clearFilter()
		return
	}
	query := strings.ToLower(m.filter)
	filtered := make([]*task.Task, 0, len(m.allTasks))
	for _, t := range m.allTasks {
		haystack := strings.ToLower(strings.Join([]string{
			t.Title,
			string(t.State),
			strings.Join(t.Tags, " "),
			t.Body,
		}, "\n"))
		if strings.Contains(haystack, query) {
			filtered = append(filtered, t)
		}
	}
	m.tasks = filtered
	m.cursor = 0
	m.contentScroll = 0
}

func (m *model) clearFilter() {
	m.filter = ""
	m.tasks = m.allTasks
	m.cursor = 0
	m.contentScroll = 0
}

// groupStartAt walks back to the first task sharing index i's canonical state.
func (m model) groupStartAt(i int) int {
	key := canonicalizeState(m.stateCatalog, m.tasks[i].State)
	for i > 0 && canonicalizeState(m.stateCatalog, m.tasks[i-1].State) == key {
		i--
	}
	return i
}

// nextGroupStart returns the first task of the next state group after the
// cursor, wrapping to the first task.
func (m model) nextGroupStart() int {
	key := canonicalizeState(m.stateCatalog, m.tasks[m.cursor].State)
	for i := m.cursor + 1; i < len(m.tasks); i++ {
		if canonicalizeState(m.stateCatalog, m.tasks[i].State) != key {
			return i
		}
	}
	return 0
}

// prevGroupStart returns the head of the current state group, or — when
// already at a group head — the head of the previous group, wrapping.
func (m model) prevGroupStart() int {
	start := m.groupStartAt(m.cursor)
	if start < m.cursor {
		return start
	}
	prev := start - 1
	if prev < 0 {
		prev = len(m.tasks) - 1
	}
	return m.groupStartAt(prev)
}

// createBrowseTask creates a task in the browse scope via the same core the
// CLI uses (under the project write lock), clears any filter, and moves the
// cursor to it. The input accepts the full pin creation grammar.
func (m *model) createBrowseTask(input string) {
	if m.root == "" {
		m.err = fmt.Errorf("cannot create task: unknown project root")
		return
	}
	var created *task.Task
	err := withProjectWriteLock(m.root, func() error {
		t, err := createTaskInCwd(m.browseCreateArgs(input), createFlags{})
		if err != nil {
			return err
		}
		created = t
		return nil
	})
	if err != nil {
		m.err = err
		return
	}
	m.allTasks = append(m.allTasks, created)
	sortBrowseTasks(m.allTasks, m.stateCatalog)
	m.clearFilter()
	for i, t := range m.tasks {
		if t == created {
			m.cursor = i
			break
		}
	}
}

// browseCreateArgs tokenizes free-form input from the new-task prompt into
// CLI-shaped args: an optional leading state token, inline modifiers
// (pri:2, tags:{x}, by:friday) pulled out, and every remaining word joined
// into a single title arg (the CLI requires the title as one argument).
func (m model) browseCreateArgs(input string) []string {
	fields := strings.Fields(input)
	out := []string{}
	start := 0
	if len(fields) > 1 && m.stateCatalog != nil {
		if _, ok := m.stateCatalog.Resolve(fields[0]); ok {
			out = append(out, fields[0])
			start = 1
		}
	}
	titleParts := []string{}
	mods := []string{}
	for _, field := range fields[start:] {
		if _, _, ok, inline := parseModifierToken(field); ok && inline {
			mods = append(mods, field)
			continue
		}
		titleParts = append(titleParts, field)
	}
	out = append(out, strings.Join(titleParts, " "))
	return append(out, mods...)
}

func sortBrowseTasks(tasks []*task.Task, catalog *config.StateCatalog) {
	orderIndex := buildStateOrderIndex(catalog, tasks)
	sort.Slice(tasks, func(i, j int) bool {
		stateA := canonicalizeState(catalog, tasks[i].State)
		stateB := canonicalizeState(catalog, tasks[j].State)
		ai, _ := orderIndexForState(orderIndex, stateA)
		aj, _ := orderIndexForState(orderIndex, stateB)
		if ai == aj {
			return tasks[i].ID < tasks[j].ID
		}
		return ai < aj
	})
}

func (m model) clampContentScroll(scroll int) int {
	if scroll < 0 {
		return 0
	}
	maxScroll := m.maxContentScroll()
	if scroll > maxScroll {
		return maxScroll
	}
	return scroll
}

func (m model) maxContentScroll() int {
	if len(m.tasks) == 0 || m.cursor < 0 || m.cursor >= len(m.tasks) || m.width == 0 {
		return 0
	}
	currentTask := m.tasks[m.cursor]
	_, contentWidth := m.paneWidths()
	mainContent := renderBrowseContent(currentTask, contentWidth, m.stateCatalog)
	helpHeight := lipgloss.Height(m.wrapHelp(m.browseHelpText()))
	fullContentHeight := lipgloss.Height(mainContent)
	topPad := browseTopPadding(m.height, fullContentHeight, helpHeight)
	if m.split() {
		topPad = 0
	}
	viewportHeight := m.bodyHeight(topPad, helpHeight)
	_, _, maxScroll := scrollBrowseContent(mainContent, viewportHeight, 0)
	return maxScroll
}

// applyClose closes the current ticket with a reason, in one write.
func applyClose(m model, newState task.State, resolution string) (model, tea.Cmd) {
	if len(m.tasks) == 0 {
		return m, nil
	}
	if err := mutateBrowseTask(m.tasks[m.cursor], func(fresh *task.Task) {
		previous := fresh.State
		if previous != newState {
			changeState(fresh, newState)
			addLog(fresh, fmt.Sprintf("State changed from %s to %s", previous, newState))
		}
		fresh.Resolution = resolution
		if resolution != "duplicate" {
			fresh.DuplicateOf = ""
		}
		addLog(fresh, "Resolved as "+resolution)
	}); err != nil {
		m.err = err
	}
	if m.cursor < len(m.tasks)-1 {
		m.cursor++
		m.contentScroll = 0
	}
	return m, nil
}

func applyStateChange(m model, newState task.State) (model, tea.Cmd) {
	if len(m.tasks) == 0 {
		return m, nil
	}
	currentTask := m.tasks[m.cursor]
	oldState := currentTask.State
	if oldState != newState {
		if err := mutateBrowseTask(currentTask, func(fresh *task.Task) {
			previous := fresh.State
			changeState(fresh, newState)
			addLog(fresh, fmt.Sprintf("State changed from %s to %s", previous, newState))
			if newState == task.StateBegun {
				claimTask(fresh)
			}
		}); err != nil {
			m.err = err
		}
	}
	if m.cursor < len(m.tasks)-1 {
		m.cursor++
		m.contentScroll = 0
	}
	return m, nil
}

func applyPriorityChange(m model, key string) (model, tea.Cmd) {
	if len(m.tasks) == 0 {
		return m, nil
	}
	newPriority, ok := parsePriorityKey(key)
	if !ok {
		return m, nil
	}
	currentTask := m.tasks[m.cursor]
	oldPriority := currentTask.Priority
	if oldPriority != newPriority {
		if err := mutateBrowseTask(currentTask, func(fresh *task.Task) {
			previous := fresh.Priority
			fresh.Priority = newPriority
			fresh.UpdatedAt = time.Now()
			addLog(fresh, fmt.Sprintf("Priority changed from %d to %d", previous, newPriority))
		}); err != nil {
			m.err = err
		}
	}
	return m, nil
}

func mutateBrowseTask(current *task.Task, mutate func(*task.Task)) error {
	// walk up to the scope: a task may sit in a subfolder (tasks/private),
	// and assuming one level skipped the lock for those
	root := filepath.Dir(filepath.Dir(current.Path))
	for dir, i := filepath.Dir(current.Path), 0; i < 8; dir, i = filepath.Dir(dir), i+1 {
		if info, err := os.Stat(filepath.Join(dir, config.PunchlistDir)); err == nil && info.IsDir() {
			root = dir
			break
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	write := func() error {
		fresh, err := loadTask(current.Path)
		if err != nil {
			return err
		}
		mutate(fresh)
		// the TUI cannot print a warning mid-render; a refusal it can show
		if _, err := secretVerdict(fresh, fresh.Path, false); err != nil {
			return err
		}
		if err := fresh.Write(fresh.Path); err != nil {
			return err
		}
		*current = *fresh
		return nil
	}
	if info, err := os.Stat(filepath.Join(root, config.PunchlistDir)); err != nil || !info.IsDir() {
		return write() // standalone task fixture/file, outside a Punchlist scope
	}
	return withProjectWriteLock(root, write)
}

func parsePriorityKey(key string) (int, bool) {
	if key == "0" {
		return 10, true
	}
	value, err := strconv.Atoi(key)
	if err != nil {
		return 0, false
	}
	if value < 0 || value > 9 {
		return 0, false
	}
	return value, true
}

func addNote(t *task.Task, message string) {
	noteEntry := fmt.Sprintf("- %s: %s", time.Now().UTC().Format(time.RFC3339), message)
	preBody, logSection, afterLog, logFound := splitSection(t.Body, "## Log")
	if logFound {
		preBody = joinBlocks(preBody, afterLog)
	}

	beforeNotes, notesSection, afterNotes, notesFound := splitSection(preBody, "## Notes")
	if !notesFound {
		notesSection = "## Notes"
	}

	notesSection = appendEntry(notesSection, noteEntry)
	newPreBody := joinBlocks(beforeNotes, notesSection, afterNotes)
	if logFound {
		t.Body = joinBlocks(newPreBody, logSection)
	} else {
		t.Body = newPreBody
	}
	t.UpdatedAt = time.Now()
}

func addLog(t *task.Task, message string) {
	logEntry := formatLogEntry(time.Now(), message, currentActor())
	preBody, logSection, afterLog, logFound := splitSection(t.Body, "## Log")
	if !logFound {
		logSection = "## Log"
	}
	logSection = appendEntry(logSection, logEntry)
	newBody := joinBlocks(preBody, afterLog, logSection)
	t.Body = newBody
	t.UpdatedAt = time.Now()
}

// changeState is the one place a state is set, so it is also where a
// resolution is kept true: finishing records "changed", and any other move
// clears it (a reopened ticket has not ended; a NOTDO gets its reason from
// the command that closed it, see resolveClose).
func changeState(t *task.Task, newState task.State) {
	t.State = newState
	t.Resolution = ""
	t.DuplicateOf = "" // a reopened ticket is no longer a copy of another
	if stateRoleOf(newState) == "DONE" {
		t.Resolution = task.ResolutionChanged
	}
	if r := stateResolutionOf(newState); r != "" {
		t.Resolution = r // a state that says how the ticket ended (DUPLICATE)
	}
	t.UpdatedAt = time.Now()
	if newState == task.StateBegun {
		now := time.Now()
		t.StartedAt = &now
	} else if stateRoleOf(newState) == "DONE" {
		now := time.Now()
		t.CompletedAt = &now
	}
}

func formatDisplayTimestamp(ts string) string {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return ts
	}
	return t.Local().Format("2006-01-02-1504")
}

func browseSummaryLine(t *task.Task, idWidth, contentWidth, titleMaxLen int, catalog *config.StateCatalog) string {
	if contentWidth <= 0 {
		contentWidth = 1
	}
	idStr := fmt.Sprintf("%*d", idWidth, t.ID)
	if contentWidth <= idWidth+1 {
		idStr = fmt.Sprintf("%d", t.ID)
	}
	stateStr := canonicalizeState(catalog, t.State)

	suffixParts := []string{}
	if t.Priority > 0 {
		suffixParts = append(suffixParts, task.PriorityLabel(t.Priority))
	}
	if t.Due != nil {
		suffixParts = append(suffixParts, fmt.Sprintf("due:%s", formatDueDate(t.Due)))
	}
	if len(t.Tags) > 0 {
		suffixParts = append(suffixParts, fmt.Sprintf("{%s}", strings.Join(t.Tags, ",")))
	}

	base := strings.Join([]string{idStr, stateStr}, " ")
	suffix := strings.Join(suffixParts, " ")

	available := contentWidth - len(base)
	if suffix != "" {
		available -= 1 + len(suffix)
	}
	if available < 0 {
		available = 0
	}
	if titleMaxLen > 0 && titleMaxLen < available {
		available = titleMaxLen
	}

	title := ""
	if available > 0 {
		title = truncateWithEllipsis(t.Title, available)
	}

	parts := []string{base}
	if title != "" {
		parts = append(parts, title)
	}
	if suffix != "" {
		parts = append(parts, suffix)
	}
	line := strings.Join(parts, " ")
	if contentWidth > 0 && len(line) > contentWidth {
		line = truncateWithEllipsis(line, contentWidth)
	}
	if strings.TrimSpace(line) == "" {
		line = fmt.Sprintf("%d", t.ID)
	}
	return line
}

func (m model) View() string {
	if len(m.tasks) == 0 {
		message := "No tasks to display."
		if m.filter != "" {
			message = fmt.Sprintf("No tasks match filter %q — esc to clear, / to edit.", m.filter)
		}
		if m.mode == modeFilter {
			message += "\n\nenter: apply filter  esc: cancel\n" + m.textinput.View()
		}
		return applyLeftMargin(message, m.margin)
	}
	if m.width == 0 {
		return "..."
	}

	var mainContent string
	var help string

	currentTask := m.tasks[m.cursor]
	listWidth, contentWidth := m.paneWidths()
	mainContent = renderBrowseContent(currentTask, contentWidth, m.stateCatalog)
	debugEnabled := browseDebugEnabled()

	switch m.mode {
	case modeNote:
		help = "enter: save note  esc: cancel\n" + m.textinput.View()
	case modeFilter:
		help = "enter: apply filter  esc: cancel\n" + m.textinput.View()
	case modeNew:
		help = "enter: create task  esc: cancel\n" + m.textinput.View()
	case modeReason:
		help = "Why is it not being done?  enter: close it with that reason  esc: cancel\n" + m.textinput.View()
		if m.err != nil {
			help += "\n" + m.err.Error()
		}
	default: // modeBrowse
		help = m.browseHelpText()
	}
	if debugEnabled {
		titleLen := len([]rune(currentTask.Title))
		help = fmt.Sprintf(
			"%s\ndebug w=%d h=%d m=%d c=%d title=%d main=%q",
			help,
			m.width,
			m.height,
			m.margin,
			contentWidth,
			titleLen,
			mainContent,
		)
	}

	help = m.wrapHelp(help)

	helpHeight := lipgloss.Height(help)
	fullContentHeight := lipgloss.Height(mainContent)
	topPad := browseTopPadding(m.height, fullContentHeight, helpHeight)
	if m.split() {
		topPad = 0
	}
	viewportHeight := m.bodyHeight(topPad, helpHeight)
	mainContent, _, _ = scrollBrowseContent(mainContent, viewportHeight, m.contentScroll)
	if m.split() {
		mainContent = joinPanes(m.browseList(listWidth, viewportHeight), mainContent, listWidth, viewportHeight)
	}
	contentHeight := lipgloss.Height(mainContent)
	spacerHeight := m.height - topPad - contentHeight - helpHeight
	if spacerHeight < 0 {
		spacerHeight = 0
	}
	spacer := strings.Repeat("\n", spacerHeight)
	if spacer == "" {
		spacer = "\n"
	}
	topSpacer := strings.Repeat("\n", topPad)

	if browsePlainEnabled() {
		return topSpacer + mainContent + spacer + help
	}
	view := contentStyle.Render(mainContent) + spacer + helpStyle.Render(help)
	if topSpacer != "" {
		view = topSpacer + view
	}
	return applyLeftMargin(view, m.viewMargin())
}

// bodyHeight is the lines left for the task above the footer. The split pads
// to the full body, so it keeps one line between the panes and the footer.
func (m model) bodyHeight(topPad, helpHeight int) int {
	height := m.height - topPad - helpHeight
	if m.split() {
		height--
	}
	return max(height, 1)
}

// wrapHelp wraps footer text to the content width so its logical line count
// matches the terminal rows it occupies — an overflowing View makes bubbletea
// silently drop lines from the top of the screen.
func (m model) wrapHelp(help string) string {
	if browsePlainEnabled() || browseNoWrapEnabled() {
		return help
	}
	return wrapBrowseText(help, browseContentWidth(m.width, m.viewMargin()))
}

func (m model) browseHelpText() string {
	stateHelp := ""
	if m.stateHelpLine != "" {
		stateHelp = m.stateHelpLine + "  "
	}
	filterHint := ""
	if m.err != nil {
		filterHint += fmt.Sprintf("error: %v\n", m.err)
	}
	if m.filter != "" {
		filterHint += fmt.Sprintf("filter:%q  esc:clear\n", m.filter)
	}
	return filterHint +
		"h/l: prev/next task  j/k: scroll  tab: next group  /: filter  o: list\n" +
		stateHelp +
		"n:new  N:note  e:edit  1-0:pri  q:quit"
}

func newBrowseCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "browse [state]",
		Short:             "Browse tasks in an interactive viewer",
		Long:              "Browse tasks in an interactive full-screen viewer. On a terminal 100 columns or wider the task list sits beside the task; o hides it. Keys: h/l (or \u2190/\u2192) to move between tasks, j/k (or \u2191/\u2193) to scroll, tab/shift+tab to jump between state groups, gg/G to jump to first/last task, / to filter, state hotkeys to update state and advance, n to create a task, N to add a note, e to edit, q to quit.",
		ValidArgsFunction: stateArgCompletion,
		RunE: func(cmd *cobra.Command, args []string) error {
			stateCatalog, err := loadStateCatalog()
			if err != nil {
				return fmt.Errorf("error loading state config: %w", err)
			}
			if browseSmokeEnabled() {
				fmt.Println("browse smoke ok")
				return nil
			}
			browseMargin = loadBrowseMargin()

			tasksPath, err := tasksDir()
			if err != nil {
				if printNotPunchlistError(err) {
					return nil
				}
				return fmt.Errorf("error locating tasks: %w", err)
			}

			if _, err := os.Stat(tasksPath); os.IsNotExist(err) {
				fmt.Println("No tasks found.")
				return nil
			}

			filterToken := ""
			if len(args) > 0 {
				filterToken = strings.TrimSpace(args[0])
			}

			var allTasks []*task.Task
			err = filepath.WalkDir(tasksPath, func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if !d.IsDir() && strings.HasSuffix(d.Name(), ".md") && !shadowedByPrivate(tasksPath, path) {
					t, err := loadTask(path)
					if err != nil {
						return nil
					}
					if filterToken != "" && !compareState(stateCatalog, t.State, filterToken) {
						return nil
					}
					allTasks = append(allTasks, t)
				}
				return nil
			})
			if err != nil {
				return fmt.Errorf("error listing tasks: %w", err)
			}

			sortBrowseTasks(allTasks, stateCatalog)
			if browseNoTuiEnabled() {
				if len(allTasks) == 0 {
					fmt.Println("No tasks found.")
					return nil
				}
				contentWidth := 80
				fmt.Println(renderBrowseContent(allTasks[0], contentWidth, stateCatalog))
				return nil
			}
			p := tea.NewProgram(initialModel(allTasks, stateCatalog, filepath.Dir(tasksPath)), tea.WithAltScreen(), tea.WithMouseCellMotion())
			if _, err := p.Run(); err != nil {
				return fmt.Errorf("error running browse program: %w", err)
			}
			return nil
		},
	}
	return cmd
}

func loadBrowseMargin() int {
	cfg, err := config.LoadConfig()
	if err != nil || cfg.BrowseMargin <= 0 {
		return config.DefaultBrowseMargin()
	}
	return cfg.BrowseMargin
}

func effectiveBrowseMargin(width int) int {
	if width <= 0 {
		return browseMargin
	}
	maxMargin := (width - 5) / 2
	if maxMargin < 0 {
		maxMargin = 0
	}
	if browseMargin > maxMargin {
		return maxMargin
	}
	return browseMargin
}

func browseContentWidth(width, margin int) int {
	contentWidth := width - (margin * 2) - 4
	if contentWidth < 1 {
		return 1
	}
	return contentWidth
}

func browseDebugEnabled() bool {
	return strings.TrimSpace(os.Getenv("PIN_BROWSE_DEBUG")) != ""
}

func browsePlainEnabled() bool {
	return strings.TrimSpace(os.Getenv("PIN_BROWSE_PLAIN")) != ""
}

func browseNoWrapEnabled() bool {
	return strings.TrimSpace(os.Getenv("PIN_BROWSE_NO_WRAP")) != ""
}

func browseNoTuiEnabled() bool {
	return strings.TrimSpace(os.Getenv("PIN_BROWSE_NO_TUI")) != ""
}

func browseSmokeEnabled() bool {
	return strings.TrimSpace(os.Getenv("PIN_BROWSE_SMOKE")) != ""
}

func browseTopPadding(height, contentHeight, helpHeight int) int {
	available := height - contentHeight - helpHeight
	if available <= 0 {
		return 0
	}
	return 1
}

func browseScrollPage(height int) int {
	page := height - 5
	if page < 1 {
		return 1
	}
	return page
}

func scrollBrowseContent(content string, viewportHeight, scroll int) (string, int, int) {
	if viewportHeight <= 0 {
		viewportHeight = 1
	}
	lines := strings.Split(content, "\n")
	maxScroll := len(lines) - viewportHeight
	if maxScroll < 0 {
		maxScroll = 0
	}
	if scroll < 0 {
		scroll = 0
	}
	if scroll > maxScroll {
		scroll = maxScroll
	}
	end := scroll + viewportHeight
	if end > len(lines) {
		end = len(lines)
	}
	return strings.Join(lines[scroll:end], "\n"), scroll, maxScroll
}

func applyLeftMargin(text string, margin int) string {
	if margin <= 0 {
		return text
	}
	padding := strings.Repeat(" ", margin)
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = padding + line
	}
	return strings.Join(lines, "\n")
}

func renderBrowseContent(t *task.Task, width int, catalog *config.StateCatalog) string {
	age := formatAge(t.CreatedAt)
	metaLine := fmt.Sprintf("%d %s (%s)", t.ID, canonicalizeState(catalog, t.State), age)
	if len(t.Tags) > 0 {
		metaLine = fmt.Sprintf("%s {%s}", metaLine, strings.Join(t.Tags, ","))
	}
	titleLine := lipgloss.NewStyle().Bold(true).Render(t.Title)

	notes := sectionEntries(t.Body, "## Notes")
	logs := sectionEntries(t.Body, "## Log")
	details := truncateBrowseBlock(browseBodyDetails(t.Title, t.Body))
	notes = truncateBrowseEntries(notes)
	logs = truncateBrowseEntries(logs)

	lines := []string{metaLine, "", titleLine}
	if details != "" {
		lines = append(lines, "", details)
	}
	if len(notes) > 0 {
		lines = append(lines, "", "NOTES", strings.Join(notes, "\n"))
	}
	if len(logs) > 0 {
		lines = append(lines, "", "STATUS LOG", strings.Join(logs, "\n"))
	}
	block := strings.Join(lines, "\n")
	if width <= 0 {
		return truncateBrowseBlock(block)
	}
	if browsePlainEnabled() || browseNoWrapEnabled() {
		return truncateBrowseBlock(block)
	}
	return wrapBrowseText(truncateBrowseBlock(block), width)
}

func stripTitleFromBody(title, body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return body
	}
	lines := strings.Split(body, "\n")
	first := strings.TrimSpace(lines[0])
	if strings.HasPrefix(first, "#") {
		trimmed := strings.TrimSpace(strings.TrimLeft(first, "#"))
		if strings.EqualFold(trimmed, strings.TrimSpace(title)) {
			return strings.TrimSpace(strings.Join(lines[1:], "\n"))
		}
	}
	return body
}

func wrapBrowseText(text string, width int) string {
	if width <= 0 {
		return text
	}
	style := lipgloss.NewStyle().Width(width)
	return style.Render(text)
}

func browseMaxContentLen() int {
	return 12000
}

func buildStateHelpLine(catalog *config.StateCatalog) string {
	if catalog == nil {
		return ""
	}
	ordered := catalog.SortStates()
	parts := []string{}
	for _, st := range ordered {
		hotkey := strings.TrimSpace(st.TuiHotkey)
		if hotkey == "" {
			continue
		}
		if _, reserved := browseNavKeys[hotkey]; reserved {
			continue // shadowed by a browse nav key; unreachable, keep help honest
		}
		label := strings.ToLower(st.Name)
		parts = append(parts, fmt.Sprintf("%s:%s", hotkey, label))
	}
	return strings.Join(parts, "  ")
}

func truncateBrowseBlock(text string) string {
	limit := browseMaxContentLen()
	if limit <= 0 || len(text) <= limit {
		return text
	}
	return text[:limit] + "\n… (truncated)"
}

func truncateBrowseEntries(entries []string) []string {
	if len(entries) == 0 {
		return entries
	}
	limit := browseMaxContentLen()
	total := 0
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if total+len(entry) > limit {
			out = append(out, "… (truncated)")
			break
		}
		out = append(out, entry)
		total += len(entry) + 1
	}
	return out
}

func formatFriendlyTimestamp(ts time.Time) string {
	abs := ts.Local().Format("Jan 2, 2006 · 3:04pm")
	rel := formatRelativeTime(ts)
	if rel == "" {
		return abs
	}
	return fmt.Sprintf("%s (%s)", abs, rel)
}

func formatRelativeTime(ts time.Time) string {
	now := time.Now()
	diff := now.Sub(ts)
	if diff < 0 {
		diff = -diff
	}

	const minute = time.Minute
	const hour = time.Hour
	const day = 24 * hour
	const week = 7 * day
	const month = 30 * day
	const year = 365 * day

	switch {
	case diff < minute:
		return "just now"
	case diff < hour:
		return pluralizeDuration(int(diff/minute), "minute")
	case diff < day:
		return pluralizeDuration(int(diff/hour), "hour")
	case diff < week:
		return pluralizeDuration(int(diff/day), "day")
	case diff < month:
		return pluralizeDuration(int(diff/week), "week")
	case diff < year:
		return pluralizeDuration(int(diff/month), "month")
	default:
		return pluralizeDuration(int(diff/year), "year")
	}
}

func pluralizeDuration(value int, unit string) string {
	if value == 1 {
		return fmt.Sprintf("1 %s ago", unit)
	}
	return fmt.Sprintf("%d %ss ago", value, unit)
}

func sectionEntries(body, heading string) []string {
	_, section, _, found := splitSection(body, heading)
	if !found {
		return nil
	}
	lines := strings.Split(section, "\n")
	entries := make([]string, 0, len(lines))
	for i, line := range lines {
		if i == 0 && strings.HasPrefix(strings.TrimSpace(line), "##") {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "- ") {
			trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
		}
		entries = append(entries, formatEntryTimestamp(trimmed))
	}
	return entries
}

func browseBodyDetails(title, body string) string {
	body = strings.TrimSpace(stripTitleFromBody(title, body))
	if body == "" {
		return ""
	}
	beforeNotes, _, afterNotes, notesFound := splitSection(body, "## Notes")
	cleaned := body
	if notesFound {
		cleaned = joinBlocks(beforeNotes, afterNotes)
	}
	beforeLog, _, afterLog, logFound := splitSection(cleaned, "## Log")
	if logFound {
		cleaned = joinBlocks(beforeLog, afterLog)
	}
	return strings.TrimSpace(cleaned)
}

func formatEntryTimestamp(line string) string {
	rest := strings.TrimSpace(line)
	colonIdx := strings.Index(rest, ": ")
	if colonIdx == -1 {
		return line
	}
	rawTs := strings.TrimSpace(rest[:colonIdx])
	parsed, err := time.Parse(time.RFC3339, rawTs)
	if err != nil {
		return line
	}
	chrono := parsed.Local().Format("2006-0102-1504")
	return fmt.Sprintf("%s%s", chrono, rest[colonIdx:])
}

func formatAge(created time.Time) string {
	now := time.Now()
	diff := now.Sub(created)
	if diff < 0 {
		diff = -diff
	}

	days := int(diff / (24 * time.Hour))
	diff -= time.Duration(days) * 24 * time.Hour
	hours := int(diff / time.Hour)
	diff -= time.Duration(hours) * time.Hour
	minutes := int(diff / time.Minute)
	diff -= time.Duration(minutes) * time.Minute
	seconds := int(diff / time.Second)

	switch {
	case days > 0:
		return fmt.Sprintf("%s, %s old", pluralizeAge(days, "day"), pluralizeAge(hours, "hour"))
	case hours > 0:
		return fmt.Sprintf("%s, %s old", pluralizeAge(hours, "hour"), pluralizeAge(minutes, "minute"))
	case minutes > 0:
		return fmt.Sprintf("%s, %s old", pluralizeAge(minutes, "minute"), pluralizeAge(seconds, "second"))
	default:
		if seconds < 1 {
			return "just now"
		}
		return fmt.Sprintf("%s old", pluralizeAge(seconds, "second"))
	}
}

func pluralizeAge(value int, unit string) string {
	if value == 1 {
		return fmt.Sprintf("1 %s", unit)
	}
	return fmt.Sprintf("%d %ss", value, unit)
}
