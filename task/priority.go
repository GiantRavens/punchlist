package task

import (
	"fmt"
	"strconv"
	"strings"
)

// Priority follows the four ranks Apple's Radar used. It is stored as the
// plain integer it always was (`priority: 1`), so no file changes; P1 to P4
// are how pin says and reads it. A ticket with no priority has not been
// screened: nobody has decided how much it matters.
//
// 5 to 10 stay valid, because files that hold them exist. They have no name
// and print the old way.
const (
	PriorityUnscreened = 0
	PriorityMax        = 10
)

var priorityNames = map[int]string{
	1: "show stopper",
	2: "expected",
	3: "important",
	4: "nice to have",
}

// PriorityName is the meaning of a rank ("show stopper"), or "" for a value
// outside P1 to P4.
func PriorityName(p int) string { return priorityNames[p] }

// PriorityLabel is how a priority prints in a list: P1 to P4, pri:N above
// that, and "" when the ticket is unscreened.
func PriorityLabel(p int) string {
	switch {
	case p <= 0:
		return ""
	case p <= 4:
		return "P" + strconv.Itoa(p)
	default:
		return fmt.Sprintf("pri:%d", p)
	}
}

// PriorityWords is the label with its meaning, for a sentence: "P1, show
// stopper", "priority 7", "unscreened".
func PriorityWords(p int) string {
	switch {
	case p <= 0:
		return "unscreened"
	case p <= 4:
		return PriorityLabel(p) + ", " + PriorityName(p)
	default:
		return "priority " + strconv.Itoa(p)
	}
}

// ParsePriority reads what a person types: 1, p1, P1, and 0, none or
// unscreened to clear it.
func ParsePriority(s string) (int, error) {
	v := strings.ToLower(strings.TrimSpace(s))
	switch v {
	case "none", "unscreened", "clear":
		return PriorityUnscreened, nil
	}
	n, err := strconv.Atoi(strings.TrimPrefix(v, "p"))
	if err != nil {
		return 0, fmt.Errorf("invalid priority %q: use p1 to p4 (or 1 to %d), and 0 or none to clear it", s, PriorityMax)
	}
	if n < 0 || n > PriorityMax {
		return 0, fmt.Errorf("priority must be between 0 and %d, got %d", PriorityMax, n)
	}
	return n, nil
}
