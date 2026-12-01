package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"punchlist/config"
)

func triageJSON(cs *cloneSet, name string) triageReply {
	cs.t.Helper()
	var r triageReply
	out := cs.pin(name, "triage", "--json")
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		cs.t.Fatalf("pin triage --json: %v\n%s", err, out)
	}
	return r
}

func readyTitles(cs *cloneSet, name string) string {
	var titles []string
	for _, t := range lsJSON(cs, name, "--ready") {
		titles = append(titles, t.Title)
	}
	return strings.Join(titles, "|")
}

// PROPOSED is known everywhere, including a scope whose config lists its
// states and was written before the state existed.
func TestProposedIsBuiltIn(t *testing.T) {
	cat, err := config.BuildStateCatalog(&config.Config{States: []config.StateConfig{
		{Name: "TODO"}, {Name: "DONE", TuiHotkey: "p"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := cat.Resolve("proposed"); !ok || got != "PROPOSED" {
		t.Fatalf("PROPOSED resolves in a scope that never listed it: %q %v", got, ok)
	}
	if cat.HotkeyMap()["p"] != "DONE" {
		t.Fatalf("the scope's own hotkey is left alone: %v", cat.HotkeyMap())
	}
	// a scope that already uses the name for something of its own keeps it
	cat, err = config.BuildStateCatalog(&config.Config{States: []config.StateConfig{
		{Name: "TODO"}, {Name: "IDEA", Aliases: []string{"proposed"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := cat.Resolve("PROPOSED"); got != "IDEA" {
		t.Fatalf("an existing claim on the name stands: %q", got)
	}
}

// pin #63 acceptance 1: in a scope that triages, a contributor's ticket is
// born PROPOSED and is not ready until a maintainer moves it to TODO.
func TestTriageHoldsContributorTickets(t *testing.T) {
	bin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.as("alice", "todo", "before triage")
	out := cs.as("alice", "triage", "on")
	if !strings.Contains(out, "Maintainers: alice") {
		t.Fatalf("the one who turns triage on is the first maintainer:\n%s", out)
	}
	cs.as("alice", "todo", "a maintainer's ticket")

	// bob is not a maintainer
	stdout, stderr, err := func() (string, string, error) {
		c := pinProcess(bin, cs, "alice", "bob@test", "todo", "a contributor's idea", "pri:1")
		var o, e strings.Builder
		c.Stdout, c.Stderr = &o, &e
		err := c.Run()
		return o.String(), e.String(), err
	}()
	if err != nil {
		t.Fatalf("a contributor may create: %v\n%s", err, stderr)
	}
	if !strings.Contains(stderr, "created as PROPOSED") {
		t.Fatalf("the contributor is told:\n%s", stderr)
	}
	if lines := strings.Split(strings.TrimSpace(stdout), "\n"); !strings.HasPrefix(lines[len(lines)-1], "Created task 3: ") {
		t.Fatalf("the Created line stays last on stdout:\n%s", stdout)
	}
	if st := showJSON(cs, "alice", "3"); st.State != "PROPOSED" {
		t.Fatalf("born PROPOSED, got %s", st.State)
	}
	if got := readyTitles(cs, "alice"); strings.Contains(got, "contributor") || !strings.Contains(got, "maintainer's ticket") {
		t.Fatalf("pin ls --ready leaves the proposal out: %s", got)
	}
	if r := nextJSON(cs, "alice"); titleOf(r) == "a contributor's idea" || r.Skipped.Parked != 1 {
		t.Fatalf("pin next never picks a proposal, though it is priority 1: %+v", r)
	}

	q := triageJSON(cs, "alice")
	if !q.Triage || !q.YouAreOne || len(q.Proposed) != 1 || q.Proposed[0].ProposedBy != "bob@test" || q.Proposed[0].ID != 3 {
		t.Fatalf("the queue: %+v", q)
	}
	if text := cs.pin("alice", "triage"); !strings.Contains(text, "a contributor's idea") || !strings.Contains(text, "[bob@test]") {
		t.Fatalf("pin triage lists it:\n%s", text)
	}

	// the maintainer accepts
	cs.as("alice", "todo", "3")
	if got := readyTitles(cs, "alice"); !strings.Contains(got, "contributor") {
		t.Fatalf("accepted, so ready: %s", got)
	}
	if q := triageJSON(cs, "alice"); len(q.Proposed) != 0 {
		t.Fatalf("the queue is empty again: %+v", q.Proposed)
	}
	if out := cs.pin("alice", "doctor"); strings.Contains(out, "triage_bypassed") {
		t.Fatalf("an accepted ticket is not a bypass:\n%s", out)
	}
}

// actAs runs pin in a clone under another name.
func actAs(cs *cloneSet, clone, actor string, args ...string) string {
	cs.t.Helper()
	cs.t.Setenv("PIN_ACTOR", actor)
	return cs.pin(clone, args...)
}

// Triage is advisory: a contributor can accept their own ticket, is told so,
// and doctor lists it until a maintainer touches it.
func TestTriageBypassIsReported(t *testing.T) {
	bin := buildPin(t)
	cs := newCloneSet(t, "alice")
	cs.as("alice", "triage", "on", "alice")
	actAs(cs, "alice", "bob@test", "todo", "self service")

	c := pinProcess(bin, cs, "alice", "bob@test", "todo", "1")
	var e strings.Builder
	c.Stderr = &e
	if err := c.Run(); err != nil {
		t.Fatalf("accepting is not refused: %v\n%s", err, e.String())
	}
	if !strings.Contains(e.String(), "not one of this scope's maintainers") {
		t.Fatalf("the contributor is told the acceptance is advisory:\n%s", e.String())
	}
	out, _ := cs.pinTry("alice", "doctor")
	if !strings.Contains(out, "triage_bypassed") {
		t.Fatalf("doctor lists an open ticket no maintainer touched:\n%s", out)
	}
	// any logged change by a maintainer shows it was seen
	actAs(cs, "alice", "alice@test", "pri", "1", "2")
	if out, _ := cs.pinTry("alice", "doctor"); strings.Contains(out, "triage_bypassed") {
		t.Fatalf("a maintainer's change clears it:\n%s", out)
	}
	// a ticket older than triage is never judged
	if out, _ := cs.pinTry("alice", "doctor", "--json"); strings.Contains(out, "triage_bypassed") {
		t.Fatalf("doctor --json:\n%s", out)
	}
}

// In a sharing scope triage is about what travels: a private ticket is its
// owner's and is born as asked; sharing it is what proposes it.
func TestTriageInASharingScope(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "share", "--init")
	cs.as("alice", "triage", "on", "alice@test")
	actAs(cs, "alice", "bob@test", "todo", "bob's private note to self")
	if st := showJSON(cs, "alice", "1"); st.State != "TODO" {
		t.Fatalf("a private ticket is not held: %s", st.State)
	}
	actAs(cs, "alice", "bob@test", "todo", "--shared", "bob's shared idea")
	if st := showJSON(cs, "alice", "2"); st.State != "PROPOSED" {
		t.Fatalf("a shared ticket from a contributor is held: %s", st.State)
	}
	actAs(cs, "alice", "bob@test", "share", "1")
	if st := showJSON(cs, "alice", "1"); st.State != "PROPOSED" {
		t.Fatalf("sharing a private ticket proposes it: %s", st.State)
	}
	if shown := cs.pin("alice", "show", "1"); !strings.Contains(shown, "State changed from TODO to PROPOSED") {
		t.Fatalf("the change is logged:\n%s", shown)
	}
	// a maintainer's own tickets are not held, shared or not
	actAs(cs, "alice", "alice@test", "todo", "--shared", "alice's shared ticket")
	if st := showJSON(cs, "alice", "3"); st.State != "TODO" {
		t.Fatalf("a maintainer's ticket is born as asked: %s", st.State)
	}
	// the setting travels: it is in collab.yaml, which is tracked
	raw, err := os.ReadFile(filepath.Join(cs.dir("alice"), ".punchlist", "collab.yaml"))
	if err != nil || !strings.Contains(string(raw), "triage: true") || !strings.Contains(string(raw), "alice@test") {
		t.Fatalf("collab.yaml holds the setting: %v\n%s", err, raw)
	}
}

func TestTriageSettings(t *testing.T) {
	cs := newCloneSet(t, "alice")
	if q := triageJSON(cs, "alice"); q.Triage || q.Maintainers == nil || q.Proposed == nil {
		t.Fatalf("off by default, with empty lists not nulls: %+v", q)
	}
	cs.as("alice", "triage", "on", "alice", "@carol")
	cs.as("alice", "triage", "add", "dave@laptop", "carol")
	if q := triageJSON(cs, "alice"); strings.Join(q.Maintainers, ",") != "alice,carol,dave@laptop" || q.Since == nil {
		t.Fatalf("maintainers: %+v", q)
	}
	// a name with a host matches that host only; a bare name any host
	actAs(cs, "alice", "dave@desktop", "todo", "from the wrong machine")
	actAs(cs, "alice", "carol@anywhere", "todo", "from carol")
	if a, b := showJSON(cs, "alice", "1").State, showJSON(cs, "alice", "2").State; a != "PROPOSED" || b != "TODO" {
		t.Fatalf("dave@desktop is not dave@laptop (%s); carol is carol anywhere (%s)", a, b)
	}
	cs.as("alice", "triage", "rm", "carol")
	if _, ok := cs.pinTry("alice", "triage", "rm", "nobody"); ok {
		t.Fatal("removing someone who is not a maintainer is an error")
	}
	if _, ok := cs.pinTry("alice", "triage", "add", "7"); ok {
		t.Fatal("a number is not a name")
	}
	cs.as("alice", "triage", "off")
	actAs(cs, "alice", "bob@test", "todo", "after triage is off")
	if st := showJSON(cs, "alice", "3"); st.State != "TODO" {
		t.Fatalf("with triage off tickets are born as asked: %s", st.State)
	}
	if st := showJSON(cs, "alice", "1"); st.State != "PROPOSED" {
		t.Fatalf("a ticket already proposed stays so: %s", st.State)
	}
}

// Anyone can propose by hand, in any scope.
func TestProposeVerb(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.as("alice", "propose", "maybe a dark mode")
	cs.as("alice", "todo", "a plain ticket")
	cs.as("alice", "propose", "2")
	for _, id := range []string{"1", "2"} {
		if st := showJSON(cs, "alice", id); st.State != "PROPOSED" {
			t.Fatalf("ticket %s: %s", id, st.State)
		}
	}
	if got := readyTitles(cs, "alice"); got != "" {
		t.Fatalf("nothing proposed is ready: %q", got)
	}
	if out := cs.pin("alice", "ls", "proposed"); !strings.Contains(out, "maybe a dark mode") {
		t.Fatalf("pin ls proposed:\n%s", out)
	}
	if out, _ := cs.pinTry("alice", "doctor"); strings.Contains(out, "unknown_state") {
		t.Fatalf("PROPOSED is a known state:\n%s", out)
	}
}

// pin #63 acceptance 2: from: stores the key, pin show prints it, and the
// reverse lookup lists what a ticket spawned.
func TestFromLink(t *testing.T) {
	cs := newCloneSet(t, "alice", "bob")
	cs.pin("alice", "share", "--init", "--default", "shared")
	cs.as("alice", "todo", "rewrite the importer")
	key := showJSON(cs, "alice", "1").Key
	cs.as("alice", "todo", "the importer drops empty rows", "from:1")
	cs.as("alice", "todo", "the importer mangles dates", "from:"+key)
	cs.as("alice", "todo", "unrelated")

	raw := cs.read("alice", oneTicket(cs, "alice", "drops-empty-rows"))
	if !strings.Contains(raw, "from: "+key+"\n") {
		t.Fatalf("from: is stored as the key (%s):\n%s", key, raw)
	}
	shown := cs.pin("alice", "show", "2")
	if !strings.Contains(shown, "From: #1 TODO - rewrite the importer") {
		t.Fatalf("pin show prints where it came from:\n%s", shown)
	}
	parent := cs.pin("alice", "show", "1")
	if !strings.Contains(parent, "Spawned: 2, 3") {
		t.Fatalf("pin show lists what it spawned:\n%s", parent)
	}
	deps := cs.pin("alice", "deps", "1")
	if !strings.Contains(deps, "Spawned:") || !strings.Contains(deps, "the importer drops empty rows") || !strings.Contains(deps, "the importer mangles dates") {
		t.Fatalf("pin deps follows the link:\n%s", deps)
	}
	if d := cs.pin("alice", "deps", "3"); !strings.Contains(d, "Found while working on:") || !strings.Contains(d, "rewrite the importer") {
		t.Fatalf("pin deps on the child:\n%s", d)
	}
	var view struct {
		From    string `json:"from"`
		Spawned []int  `json:"spawned"`
	}
	if err := json.Unmarshal([]byte(cs.pin("alice", "show", "1", "--json")), &view); err != nil || len(view.Spawned) != 2 {
		t.Fatalf("show --json spawned: %v %+v", err, view)
	}
	if err := json.Unmarshal([]byte(cs.pin("alice", "show", "2", "--json")), &view); err != nil || view.From != key {
		t.Fatalf("show --json from: %v %+v", err, view)
	}
	if out := cs.pin("alice", "ls", "--json"); !strings.Contains(out, `"from": "`+key+`"`) {
		t.Fatalf("ls --json carries from:\n%s", out)
	}

	// a from: that names nothing is refused, and creates nothing
	before := len(cs.taskFiles("alice"))
	if _, ok := cs.pinTry("alice", "todo", "orphan", "from:99"); ok || len(cs.taskFiles("alice")) != before {
		t.Fatal("from: an unknown ticket must be refused")
	}

	// the link survives a merge and another clone
	cs.commitAll("alice", "tickets")
	cs.push("alice")
	if _, err := cs.pullMerge("bob"); err != nil {
		t.Fatal(err)
	}
	if shown := cs.pin("bob", "show", key); !strings.Contains(shown, "Spawned:") {
		t.Fatalf("another clone sees the link:\n%s", shown)
	}
}

// In a scope with shared numbers and no keys, from: stores the number, and
// the link still resolves after the scope moves to keys.
func TestFromLinkByNumberSurvivesMigration(t *testing.T) {
	cs := newCloneSet(t, "alice")
	cs.pin("alice", "keys", "off")
	cs.as("alice", "todo", "parent")
	cs.as("alice", "todo", "child", "from:1")
	if raw := cs.read("alice", oneTicket(cs, "alice", "child")); !strings.Contains(raw, "from: \"1\"") && !strings.Contains(raw, "from: 1") {
		t.Fatalf("from: holds the shared number:\n%s", raw)
	}
	cs.pin("alice", "keys", "--apply")
	if shown := cs.pin("alice", "show", "2"); !strings.Contains(shown, "From: #1 TODO - parent") {
		t.Fatalf("the number still names the parent after migration:\n%s", shown)
	}
	if shown := cs.pin("alice", "show", "1"); !strings.Contains(shown, "Spawned: 2") {
		t.Fatalf("and the reverse lookup holds:\n%s", shown)
	}
}
