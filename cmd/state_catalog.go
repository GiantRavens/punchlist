package cmd

import (
	"fmt"
	"punchlist/config"
	"punchlist/task"
	"sort"
	"strings"
)

func loadStateCatalog() (*config.StateCatalog, error) {
	cfg, err := config.LoadConfig()
	if err != nil {
		return config.DefaultStateCatalog(), nil
	}
	catalog, err := config.BuildStateCatalog(cfg)
	if err != nil {
		return nil, err
	}
	return catalog, nil
}

func canonicalizeState(catalog *config.StateCatalog, state task.State) string {
	if catalog == nil {
		return strings.ToUpper(strings.TrimSpace(string(state)))
	}
	return catalog.Canonicalize(string(state))
}

// stateRoles are the states pin's own logic knows by what they mean.
var stateRoles = []string{"TODO", "BEGUN", "DONE", "NOTDO", "PROPOSED", "BLOCKED", "DEFER", "FOLLOWUP", "VERIFY"}

// stateRole says what a ticket's state means, whatever the scope calls it: a
// catalog may name its in-progress state STARTED with BEGUN as an alias, and
// its finished one SHIPPED. Comparing a canonical name with the literal
// "BEGUN" or "DONE" is wrong there (pin #22 review). A state with no role
// pin knows (BACKLOG, REVIEW) gives "".
func stateRole(catalog *config.StateCatalog, state task.State) string {
	for _, role := range stateRoles {
		if compareState(catalog, state, role) {
			return role
		}
	}
	// a state of the scope's own: what its config, or its plain name, says
	// it means (DUPLICATE is a not-done close)
	if catalog != nil {
		if role, _ := catalog.Meaning(catalog.Canonicalize(string(state))); role != "" {
			return role
		}
	}
	return ""
}

// stateResolution is the resolution a state carries by itself, if any:
// DUPLICATE ends a ticket as a duplicate without being told.
func stateResolution(catalog *config.StateCatalog, state task.State) string {
	if catalog == nil {
		return ""
	}
	role, r := catalog.Meaning(catalog.Canonicalize(string(state)))
	if r == "" || (role != "DONE" && role != "NOTDO") {
		return "" // a resolution says how a ticket ended; an open state has none
	}
	parsed, err := task.ParseResolution(r)
	if err != nil || task.ResolutionIsDone(parsed) != (role == "DONE") {
		return "" // pin doctor names the mismatch
	}
	return parsed
}

func stateResolutionOf(state task.State) string {
	catalog, err := loadStateCatalog()
	if err != nil {
		return ""
	}
	return stateResolution(catalog, state)
}

// isUnscreened says a ticket is waiting for work and has no priority. A
// closed or deferred ticket is not unscreened: nobody needs to rank it.
func isUnscreened(catalog *config.StateCatalog, t *task.Task) bool {
	if t.Priority != 0 {
		return false
	}
	switch stateRole(catalog, t.State) {
	case "TODO", "BEGUN", "BLOCKED", "PROPOSED":
		return true
	}
	return false
}

// A ticket in VERIFY has been worked and ranked; it is open, and it is not
// unscreened.

func compareState(catalog *config.StateCatalog, state task.State, filter string) bool {
	if filter == "" {
		return true
	}
	if catalog == nil {
		return strings.EqualFold(strings.TrimSpace(string(state)), strings.TrimSpace(filter))
	}
	stateCanon := catalog.Canonicalize(string(state))
	filterCanon := catalog.Canonicalize(filter)
	return stateCanon == filterCanon
}

func buildStateOrderIndex(catalog *config.StateCatalog, tasks []*task.Task) map[string]int {
	orderIndex := map[string]int{}
	if catalog != nil {
		for i, name := range catalog.Order {
			key := strings.ToUpper(strings.TrimSpace(name))
			if key != "" {
				orderIndex[key] = i
			}
		}
	}

	unknownStates := map[string]struct{}{}
	for _, t := range tasks {
		canonical := canonicalizeState(catalog, t.State)
		key := strings.ToUpper(strings.TrimSpace(canonical))
		if key == "" {
			continue
		}
		if _, ok := orderIndex[key]; ok {
			continue
		}
		unknownStates[key] = struct{}{}
	}

	if len(unknownStates) == 0 {
		return orderIndex
	}

	extraKeys := make([]string, 0, len(unknownStates))
	for key := range unknownStates {
		extraKeys = append(extraKeys, key)
	}
	sort.Strings(extraKeys)
	nextIndex := len(orderIndex)
	for _, key := range extraKeys {
		if _, ok := orderIndex[key]; ok {
			continue
		}
		orderIndex[key] = nextIndex
		nextIndex++
	}
	return orderIndex
}

func orderIndexForState(orderIndex map[string]int, state string) (int, error) {
	key := strings.ToUpper(strings.TrimSpace(state))
	if key == "" {
		return 0, fmt.Errorf("empty state")
	}
	if idx, ok := orderIndex[key]; ok {
		return idx, nil
	}
	return len(orderIndex), nil
}
