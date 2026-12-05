package task

import (
	"fmt"
	"sort"
	"strings"
)

// A resolution says how a closed ticket ended, in one word. The idea is
// Radar's: a closed problem always carried one, so a closure could be read
// later without opening the ticket. Stored as `resolution: aged-out`.
//
// There are two kinds. A done resolution goes with DONE, a not-done one with
// NOTDO, and pin refuses the wrong pairing: "done, as a duplicate" hides that
// nothing was done.
type resolutionInfo struct {
	done    bool
	meaning string
}

// ResolutionChanged is what plain `pin done` records.
const ResolutionChanged = "changed"

var resolutions = map[string]resolutionInfo{
	ResolutionChanged:          {true, "the work was done and something is different"},
	"already-satisfied":        {true, "other work had already done it"},
	"duplicate":                {false, "another ticket covers it"},
	"not-to-be-fixed":          {false, "a decision not to do it"},
	"behaves-correctly":        {false, "there was no problem"},
	"cannot-reproduce":         {false, "the problem could not be found"},
	"insufficient-information": {false, "nobody could say what was wanted"},
	"third-party":              {false, "it is someone else's to do"},
	"aged-out":                 {false, "closed by a rule because nobody touched it"},
}

// what people type, including the short forms Radar users said aloud
var resolutionAliases = map[string]string{
	"ntbf": "not-to-be-fixed", "wontfix": "not-to-be-fixed", "notdo": "not-to-be-fixed",
	"dupe": "duplicate", "dup": "duplicate",
	"satisfied": "already-satisfied", "already-done": "already-satisfied",
	"works": "behaves-correctly", "bc": "behaves-correctly",
	"cnr": "cannot-reproduce", "norepro": "cannot-reproduce",
	"insufficient": "insufficient-information", "noinfo": "insufficient-information",
	"3rd-party": "third-party", "someone-elses": "third-party",
	"aged": "aged-out", "stale": "aged-out",
	"fixed": ResolutionChanged, "done": ResolutionChanged,
}

// ParseResolution reads a typed resolution. Spaces and underscores count as
// hyphens.
func ParseResolution(s string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(s))
	v = strings.NewReplacer(" ", "-", "_", "-").Replace(v)
	if a, ok := resolutionAliases[v]; ok {
		v = a
	}
	if _, ok := resolutions[v]; !ok {
		return "", fmt.Errorf("unknown resolution %q: use one of %s", s, strings.Join(ResolutionNames(), ", "))
	}
	return v, nil
}

// ResolutionIsDone reports whether a resolution means the work was done.
func ResolutionIsDone(r string) bool { return resolutions[r].done }

// ResolutionMeaning is the one-line meaning, or "".
func ResolutionMeaning(r string) string { return resolutions[r].meaning }

// ResolutionNames lists every resolution, the done kind first.
func ResolutionNames() []string {
	names := make([]string, 0, len(resolutions))
	for n := range resolutions {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		a, b := resolutions[names[i]], resolutions[names[j]]
		if a.done != b.done {
			return a.done
		}
		return names[i] < names[j]
	})
	return names
}

// ResolutionsFor lists the resolutions that fit a done or a not-done close.
func ResolutionsFor(done bool) []string {
	var out []string
	for _, n := range ResolutionNames() {
		if resolutions[n].done == done {
			out = append(out, n)
		}
	}
	return out
}
