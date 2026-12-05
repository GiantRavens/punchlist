package task

import "testing"

func TestPriorityReadsAndPrintsTheFourRanks(t *testing.T) {
	for in, want := range map[string]int{"1": 1, "p1": 1, "P4": 4, " p2 ": 2, "0": 0, "none": 0, "unscreened": 0, "7": 7} {
		got, err := ParsePriority(in)
		if err != nil || got != want {
			t.Errorf("ParsePriority(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"p11", "-1", "high", "", "pp1"} {
		if _, err := ParsePriority(bad); err == nil {
			t.Errorf("ParsePriority(%q) was accepted", bad)
		}
	}
	for p, want := range map[int]string{0: "", 1: "P1", 4: "P4", 5: "pri:5", 10: "pri:10"} {
		if got := PriorityLabel(p); got != want {
			t.Errorf("PriorityLabel(%d) = %q, want %q", p, got, want)
		}
	}
	for p, want := range map[int]string{0: "unscreened", 1: "P1, show stopper", 2: "P2, expected", 3: "P3, important", 4: "P4, nice to have", 6: "priority 6"} {
		if got := PriorityWords(p); got != want {
			t.Errorf("PriorityWords(%d) = %q, want %q", p, got, want)
		}
	}
}
