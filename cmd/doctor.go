package cmd

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"punchlist/config"
	"punchlist/task"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// doctorFinding is one problem in one task file. Check names are stable —
// sensors key off them.
type doctorFinding struct {
	File     string `json:"file"`
	ID       int    `json:"id,omitempty"`
	Check    string `json:"check"`
	Severity string `json:"severity"` // error | warning
	Detail   string `json:"detail"`
	Fixable  bool   `json:"fixable"`
	Fixed    bool   `json:"fixed,omitempty"`
}

type doctorReport struct {
	Files    int             `json:"files"`
	Findings []doctorFinding `json:"findings"`
	Fixed    int             `json:"fixed"`
}

var doctorSectionHeadings = []string{"## Log", "## Notes", "## Acceptance"}

var (
	doctorFilenameID = regexp.MustCompile(`^(\d+)-`)
	doctorCheckbox   = regexp.MustCompile(`^- \[(.)\] `)
)

func newDoctorCmd() *cobra.Command {
	var jsonOut bool
	var fix bool
	var staged bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check task files for semantic problems (and repair safe ones with --fix)",
		Long: "Audit every task file in the scope for problems that parse cleanly but are wrong: " +
			"unknown states, duplicated sections, duplicate or mismatched ids, dangling dependencies, " +
			"malformed checkboxes, stray lines in the log, title/H1 divergence, and next_id drift. " +
			"--fix applies only mechanically safe repairs: merging duplicated Log and Notes sections " +
			"and tightening pre-1.3.2 loose lists (blank lines between entries), preserving every " +
			"entry. Judgment-shaped findings are always report-only. Exits 0 when clean (or every " +
			"finding was fixed); 1 when error/warning findings remain — cosmetic info findings never " +
			"fail the run. Consume --json for automation.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if staged {
				// the commit guard: judges the git index, needs no scope here
				return runStagedGuard()
			}
			report, err := runDoctor(fix)
			if err != nil {
				if printNotPunchlistError(err) {
					return nil
				}
				return err
			}
			// a finding may quote a line of a ticket; none may repeat a secret
			for i := range report.Findings {
				report.Findings[i].Detail = redactSecrets(report.Findings[i].Detail)
			}
			if jsonOut {
				out, err := json.MarshalIndent(report, "", "  ")
				if err != nil {
					return err
				}
				fmt.Println(string(out))
			} else {
				printDoctorReport(report, fix)
			}
			// lint-style exit status: remaining error/warning findings mean
			// the substrate is not healthy. Cosmetic info findings (loose
			// lists) never fail the run. The findings on stdout are the
			// message, so no extra stderr line — just the status for
			// scripts and sensors.
			for _, f := range report.Findings {
				if !f.Fixed && f.Severity != "info" {
					exitCode = 1
					break
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "emit findings as JSON")
	cmd.Flags().BoolVar(&fix, "fix", false, "apply mechanically safe repairs")
	cmd.Flags().BoolVar(&staged, "staged", false, "check the git index instead: private tickets, machine-local state, and credentials in ticket text (the commit guard; exits 1 on any)")
	return cmd
}

func runDoctor(fix bool) (*doctorReport, error) {
	tasksPath, err := tasksDir()
	if err != nil {
		return nil, err
	}
	root := filepath.Dir(tasksPath)

	cfg, err := config.LoadConfig()
	if err != nil {
		return nil, fmt.Errorf("error loading config: %w", err)
	}
	catalog, err := config.BuildStateCatalog(cfg)
	if err != nil {
		return nil, fmt.Errorf("error loading state config: %w", err)
	}

	report := &doctorReport{}
	// a state's role: and resolution: are read quietly, so a slip in them
	// would change nothing and say nothing; doctor says it
	for _, st := range cfg.States {
		bad := func(detail string) {
			report.Findings = append(report.Findings, doctorFinding{File: ".punchlist/config.yaml", Check: "state_meaning", Severity: "warning",
				Detail: fmt.Sprintf("state %s: %s", st.Name, detail)})
		}
		role := strings.ToUpper(strings.TrimSpace(st.Role))
		if role != "" {
			known := false
			for _, r := range config.RoleNames {
				known = known || r == role
			}
			if !known {
				bad(fmt.Sprintf("role %q is not one pin knows (%s); it is ignored", st.Role, strings.Join(config.RoleNames, ", ")))
				continue
			}
		}
		if strings.TrimSpace(st.Resolution) == "" {
			continue
		}
		r, err := task.ParseResolution(st.Resolution)
		effective, _ := catalog.Meaning(st.Name)
		switch {
		case err != nil:
			bad(err.Error() + "; it is ignored")
		case effective != "DONE" && effective != "NOTDO":
			bad(fmt.Sprintf("resolution %s on a state that does not close a ticket; give it role: done or role: notdo, or remove the line", r))
		case task.ResolutionIsDone(r) != (effective == "DONE"):
			bad(fmt.Sprintf("resolution %s does not fit role %s; it is ignored", r, strings.ToLower(effective)))
		}
	}
	idsSeen := map[int]string{}
	allIDs := map[int]struct{}{}
	maxID := 0

	var tasks []checkedTask

	err = filepath.WalkDir(tasksPath, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".md") {
			return nil
		}
		report.Files++
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			rel = path
		}
		t, parseErr := loadTask(path)
		if parseErr != nil {
			report.Findings = append(report.Findings, doctorFinding{
				File: rel, Check: "parse_error", Severity: "error", Detail: parseErr.Error(),
			})
			return nil
		}
		tasks = append(tasks, checkedTask{path: path, rel: rel, tsk: t})
		allIDs[t.ID] = struct{}{}
		if t.ID > maxID {
			maxID = t.ID
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("error walking tasks: %w", err)
	}

	// keys (pin #56): the earliest keyed task dates when this scope began
	// minting, which is what makes a later keyless task suspicious
	// sharing (pin #57): which ids are private, so a shared ticket that
	// depends on one can be named
	collab, sharing := sharingScope(root)
	var triageWas func(*task.Task) bool
	if collab.Triage {
		triageWas = triageBaseline(root, collab)
	}
	var allTasks []*task.Task
	for _, ct := range tasks {
		allTasks = append(allTasks, ct.tsk)
	}
	privateIDs := map[int]bool{}
	if sharing {
		for _, ct := range tasks {
			if isPrivatePath(root, ct.path) {
				privateIDs[ct.tsk.ID] = true
			}
		}
		if rule := gitIgnoreRule(root, "tasks/"+privateDirName+"/pin-probe.md"); rule == "" {
			if _, gitErr := gitTopLevel(root); gitErr == nil {
				report.Findings = append(report.Findings, doctorFinding{
					File: ".gitignore", Check: "private_not_ignored", Severity: "error",
					Detail: "tasks/" + privateDirName + "/ is not ignored by git, so private tickets can be committed; run `pin share --init` to restore the ignore lines",
				})
			}
		}
	}

	// git tracking something under the private folder: an ignore rule does
	// not cover a file that is already tracked
	if sharing {
		if tracked := trackedPrivatePaths(root); len(tracked) > 0 {
			report.Findings = append(report.Findings, doctorFinding{
				File: tracked[0], Check: "private_tracked", Severity: "error",
				Detail: fmt.Sprintf("git tracks %d file(s) under tasks/%s/, so every change to them is offered for commit; take them out of git, keeping the files: git rm -r --cached -- tasks/%s (what was already committed stays in history)", len(tracked), privateDirName, privateDirName),
			})
		}
	}
	for _, ct := range tasks {
		if info, statErr := os.Lstat(ct.path); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
			report.Findings = append(report.Findings, doctorFinding{
				File: ct.rel, ID: ct.tsk.ID, Check: "symlink_ticket", Severity: "error",
				Detail: "this ticket file is a symbolic link; pin reads it but will not write through it. Replace it with the file itself, or remove it",
			})
		}
	}

	// private notes (pin #67) whose ticket is gone
	if sharing {
		have := map[string]bool{}
		for _, ct := range tasks {
			if ct.tsk.Key != "" {
				have[strings.ToLower(ct.tsk.Key)] = true
			}
		}
		var orphans []string
		for key := range privateNoteKeys(root) {
			if !have[key] {
				orphans = append(orphans, key)
			}
		}
		sort.Strings(orphans)
		for _, key := range orphans {
			rel := filepath.ToSlash(filepath.Join("tasks", privateDirName, privateNotesDir, key+".notes"))
			report.Findings = append(report.Findings, doctorFinding{
				File: rel, Check: "private_notes_orphan", Severity: "info",
				Detail: "private notes for a ticket that is no longer in this scope (deleted, or removed upstream); read them, then delete the file if they are no longer wanted",
			})
		}
	}

	// local numbers (pin #58): the index must never be tracked. A committed
	// index conflicts on merge and gives one clone another clone's numbers.
	if indexInUse(root) {
		if _, gitErr := gitTopLevel(root); gitErr == nil {
			rel := ".punchlist/" + localDirName + "/" + indexFileName
			switch {
			case gitTracked(root, rel):
				report.Findings = append(report.Findings, doctorFinding{
					File: rel, Check: "local_index_tracked", Severity: "error",
					Detail: "the local number index is tracked by git; take it out with `git rm --cached " + rel + "` and run `pin keys local` to restore the ignore line",
				})
			case gitIgnoreRule(root, rel) == "":
				report.Findings = append(report.Findings, doctorFinding{
					File: ".gitignore", Check: "local_index_not_ignored", Severity: "error",
					Detail: "the local number index is not ignored by git and will be committed; run `pin keys local` to restore the ignore line",
				})
			}
		}
	}

	// a numbered file beside the key-named file of the same task
	staleTwin := map[string]string{}
	migratedByLegacy := map[int]checkedTask{}
	for _, ct := range tasks {
		if ct.tsk.LocalNumber && ct.tsk.LegacyID > 0 && ct.tsk.Key != "" {
			migratedByLegacy[ct.tsk.LegacyID] = ct
		}
	}
	for _, ct := range tasks {
		if n := leadingTaskID(filepath.Base(ct.path)); n > 0 {
			if twin, ok := migratedByLegacy[n]; ok && sameLegacyTask(ct.path, strings.ToLower(twin.tsk.Key)) {
				staleTwin[ct.path] = twin.rel
			}
		}
	}

	// legacy numbers (pin #59): two migrated tasks that both claim one old
	// number. One keeps it; the other is named so nobody trusts the number.
	legacyClaims := map[int][]checkedTask{}
	for _, ct := range tasks {
		if ct.tsk.LocalNumber && ct.tsk.LegacyID > 0 {
			legacyClaims[ct.tsk.LegacyID] = append(legacyClaims[ct.tsk.LegacyID], ct)
		}
	}
	for n, group := range legacyClaims {
		if len(group) < 2 {
			continue
		}
		keeper, why := legacyKeeper(group)
		for _, ct := range group {
			if ct.path == keeper.path {
				continue
			}
			here := fmt.Sprintf("in this checkout %d is %s", n, keeper.rel)
			if ct.tsk.ID == n {
				// the index seated the other one first and numbers never
				// change, so this checkout disagrees with a fresh clone
				here = fmt.Sprintf("this checkout already uses %d for this task, so the number means different tasks in different checkouts", n)
			}
			report.Findings = append(report.Findings, doctorFinding{
				File: ct.rel, ID: ct.tsk.ID, Check: "duplicate_legacy_id", Severity: "warning",
				Detail: fmt.Sprintf("legacy number %d is also claimed by %s, which keeps it (%s); %s. Refer to both by key (this one is %s). `pin renumber --collisions` drops the claim from this task",
					n, keeper.rel, why, here, strings.ToLower(ct.tsk.Key)),
			})
		}
	}

	keysSeen := map[string]string{}
	keysOn := keysEnabled(root)
	// keys_since is the only date that means "minting began". The age of the
	// oldest keyed task does not: an older task can be given a key later (a
	// repair, the migration), and dating from it flagged every keyless task
	// created in between.
	keysBegan := keysBeganAt(root)

	// one ticket in two places (privateTwins): reported once, on the shared
	// copy, and not as a duplicate
	privateCopy := map[string]string{}
	leftoverRel := map[string]bool{}
	relOf := map[string]string{}
	for _, ct := range tasks {
		relOf[ct.path] = ct.rel
	}
	for shared, private := range privateTwins(root) {
		if rel, ok := relOf[private]; ok {
			privateCopy[shared] = rel
			leftoverRel[relOf[shared]] = true
		}
	}

	for _, ct := range tasks {
		t := ct.tsk
		flag := func(check, severity, detail string, fixable bool) {
			report.Findings = append(report.Findings, doctorFinding{
				File: ct.rel, ID: t.ID, Check: check, Severity: severity, Detail: detail, Fixable: fixable,
			})
		}

		if m := doctorFilenameID.FindStringSubmatch(filepath.Base(ct.path)); m != nil {
			var fnID int
			fmt.Sscanf(m[1], "%d", &fnID)
			if fnID != t.ID {
				flag("id_mismatch", "error", fmt.Sprintf("filename id %d != frontmatter id %d", fnID, t.ID), false)
			}
		}
		if private, both := privateCopy[ct.path]; both {
			// one ticket in two places, not two tickets (pin #72)
			flag("shared_and_private", "warning", fmt.Sprintf("this ticket is also at %s: it was made private (most likely on another branch) and this branch still carries the shared copy. pin uses the private copy and leaves this one alone. To make it private on this branch too: `git rm` this file and commit. To keep it shared here: fold anything you need from the private copy into this file, then delete the private copy", private), false)
		}
		_, leftover := privateCopy[ct.path]
		if leftover {
			// its number and key are the private copy's: not a duplicate
		} else if twin, isTwin := staleTwin[ct.path]; isTwin {
			// not a second task: the old-name copy of one already migrated
			flag("stale_numbered_copy", "error", fmt.Sprintf("this is the pre-migration copy of %s (the migration was partly undone, most likely by git); decide which copy is current and remove the other", twin), false)
		} else if prev, dup := idsSeen[t.ID]; dup {
			flag("duplicate_id", "error", fmt.Sprintf("id %d also used by %s (repair: pin renumber --collisions)", t.ID, prev), false)
		} else {
			idsSeen[t.ID] = ct.rel
		}
		if t.LocalNumber && t.LegacyID > 0 && t.ID > 0 && t.ID != t.LegacyID {
			flag("legacy_number_moved", "info", fmt.Sprintf("this task was number %d before the migration and is number %d in this checkout; an old reference to %d means this task, so find it by key (%s)", t.LegacyID, t.ID, t.LegacyID, strings.ToLower(t.Key)), false)
		}

		if head := strings.ToLower(strings.SplitN(filepath.Base(ct.path), "-", 2)[0]); leadingTaskID(filepath.Base(ct.path)) == 0 && isKeyShaped(head) && len(head) >= keyLength && t.Key != "" && head != strings.ToLower(t.Key) {
			flag("key_mismatch", "error", fmt.Sprintf("file name says key %s but the frontmatter says %s; the frontmatter key is the task's identity, so rename the file or restore the key", head, strings.ToLower(t.Key)), false)
		}
		switch {
		case t.Key != "":
			key := strings.ToLower(t.Key)
			if len(key) < keyLength || !isKeyShaped(key) {
				flag("invalid_key", "warning", fmt.Sprintf("key %q is not %d or more base32 characters starting with a letter", t.Key, keyLength), false)
			}
			if leftover {
				// counted once, under the private copy
			} else if prev, dup := keysSeen[key]; dup {
				flag("duplicate_key", "error", fmt.Sprintf("key %s also used by %s; the task that arrived later must take a new key", key, prev), false)
			} else {
				keysSeen[key] = ct.rel
			}
		case keysOn && !keysBegan.IsZero() && t.CreatedAt.After(keysBegan):
			flag("key_missing", "warning", "no key, though this scope was already minting keys when the task was created; a pin older than 1.4.0 is creating tasks here or stripping keys on rewrite (`pin keys --apply` gives it its key back)", false)
		}

		if triageBypassed(root, collab, t, triageWas) {
			by := creatorOf(t)
			if by == "" {
				by = "someone not named in its log"
			}
			flag("triage_bypassed", "warning", fmt.Sprintf("this scope triages new tickets, and this one (made by %s, now %s) was not put into the backlog by a maintainer (%s). Look at it, then `pin triage accept ID` as a maintainer, or decline it with `pin notdo ID`", by, t.State, strings.Join(collab.Maintainers, ", ")), false)
		}
		// in a scope that shares, a from: may name a ticket private to
		// another clone, which is not a fault; elsewhere it is a loose end
		if t.From != "" && !sharing && fromTask(allTasks, t.From) == nil {
			flag("from_not_found", "info", fmt.Sprintf("from: %s names no ticket in this checkout (private in another clone, or removed)", t.From), false)
		}

		if _, known := catalog.Resolve(string(t.State)); !known {
			msg := fmt.Sprintf("state %q not in config states or ls_state_order", t.State)
			switch strings.ToUpper(strings.TrimSpace(string(t.State))) {
			case "FOLLOWUP", "CONFIRM", "REVIEW":
				msg += fmt.Sprintf(". pin no longer ships this state: move the ticket (pin block %d, pin defer %d or pin todo %d), or add FOLLOWUP to states: in .punchlist/config.yaml (`pin followup --help` shows the lines)", t.ID, t.ID, t.ID)
			}
			flag("unknown_state", "warning", msg, false)
		}

		for _, dep := range t.DepNumbers {
			if dep < 0 {
				flag("dangling_dependency", "warning", fmt.Sprintf("depends_on_keys names a key with no task in this scope (%s)", strings.Join(t.DependsOnKeys, ", ")), false)
				continue
			}
			if _, ok := allIDs[dep]; !ok {
				flag("dangling_dependency", "warning", fmt.Sprintf("depends_on %d not found in scope", dep), false)
			}
			if sharing && privateIDs[dep] && !privateIDs[t.ID] {
				flag("private_dependency", "error", fmt.Sprintf("shared ticket depends on private ticket %d, which other clones cannot see; share it or drop the dependency", dep), false)
			}
		}

		// pin #66: a ticket in the tracked folder is one commit from leaving
		if sharing && !isPrivatePath(root, ct.path) {
			if raw, readErr := os.ReadFile(ct.path); readErr == nil {
				if hits := unallowedHits(scanSecrets(string(raw)), t.ScanAllow); len(hits) > 0 {
					flag("credential_in_shared_ticket", "error", describeHits(hits)+"; take it out and say where it lives (rotate it if the ticket was ever pushed), or record a false positive with `pin share ID --allow-flagged`", false)
				}
			}
		}

		// pin #60: what a structural merge left for a person
		if hasConflictMarkers(t.Body) {
			flag("merge_conflict_markers", "error", "the body holds git conflict markers: both sides of a merge rewrote the same lines of a section. Edit that section, or run `pin resolve` if the merge is still open", false)
		}
		doneClash, claimClash := openClashes(t.Body)
		if doneClash != "" {
			flag("merge_state_clash", "warning", fmt.Sprintf("a merge settled two different states and one was DONE (%s); the state is now %s. Look, then acknowledge with `pin resolve --confirm ID`", doneClash, t.State), false)
		}
		if claimClash != "" {
			who := t.Assignee
			if who == "" {
				who = "nobody"
			}
			flag("merge_claim_clash", "warning", fmt.Sprintf("a merge found two claims on this ticket (%s); it is now assigned to %s. Sort out who is on it, then acknowledge with `pin resolve --confirm ID`", claimClash, who), false)
		}
		if said, ok := assigneeByLog(t.Body); ok && !said[t.Assignee] {
			var names []string
			for n := range said {
				if n == "" {
					n = "nobody"
				}
				names = append(names, n)
			}
			sort.Strings(names)
			now := t.Assignee
			if now == "" {
				now = "empty"
			}
			flag("assignee_mismatch", "warning", fmt.Sprintf("the log says this ticket was last assigned to %s, but the assignee field is %s. A pin older than 1.4.0 drops the field when it rewrites a ticket, and an edit by hand leaves no log line. Set it with `pin assign ID WHO`, which records the change", strings.Join(names, " or "), now), false)
		}

		if t.CreatedAt.IsZero() {
			flag("zero_timestamp", "warning", "created_at missing or unparseable", false)
		}

		for _, heading := range doctorSectionHeadings {
			if n := countHeadingLines(t.Body, heading); n > 1 {
				// Log and Notes are append-only entry lists — merging
				// duplicates is mechanically safe. Acceptance is ordered
				// (pin check addresses by index), so it stays report-only.
				fixable := heading == "## Log" || heading == "## Notes"
				flag("duplicate_section", "error", fmt.Sprintf("%d %s sections", n, heading), fixable)
			}
		}

		for _, heading := range []string{"## Log", "## Notes"} {
			if countHeadingLines(t.Body, heading) == 1 && sectionHasInternalBlanks(t.Body, heading) {
				flag("loose_list", "info", fmt.Sprintf("%s entries separated by blank lines (pre-1.3.2 loose emission)", heading), true)
			}
		}

		if unfilled := scaffoldUnfilledSections(t.Body); len(unfilled) > 0 {
			flag("scaffold_unfilled", "info",
				fmt.Sprintf("--ticket scaffold still has placeholder text in %s (fill with pin problem/approach/acceptance add)",
					strings.Join(unfilled, ", ")), false)
		}

		if h1 := firstH1(t.Body); h1 != "" && t.Title != "" {
			titleNorm := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(t.Title), "..."), "…")
			if !strings.HasPrefix(h1, titleNorm) && !strings.HasPrefix(titleNorm, h1) {
				flag("title_divergence", "warning", fmt.Sprintf("H1 %q != frontmatter title %q", truncateWithEllipsis(redactSecrets(h1), 50), truncateWithEllipsis(redactSecrets(t.Title), 50)), false)
			}
		}

		if _, logBody, _, found := splitSection(t.Body, "## Log"); found {
			for _, line := range strings.Split(logBody, "\n")[1:] {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" {
					continue
				}
				if !strings.HasPrefix(trimmed, "- ") {
					flag("log_noise", "warning", fmt.Sprintf("non-entry line in Log: %q", truncateWithEllipsis(redactSecrets(trimmed), 60)), false)
					break
				}
			}
		}

		for _, line := range strings.Split(t.Body, "\n") {
			if m := doctorCheckbox.FindStringSubmatch(line); m != nil {
				if glyph := m[1]; glyph != " " && glyph != "x" && glyph != "X" {
					flag("bad_checkbox", "warning", fmt.Sprintf("checkbox glyph %q", glyph), false)
				}
			}
		}
	}

	// with local numbers the counter in config.yaml is retired: numbers come
	// from each checkout's index, so there is nothing to drift
	if !localNumbersOn(root) && cfg.NextID <= maxID {
		report.Findings = append(report.Findings, doctorFinding{
			File: ".punchlist/config.yaml", Check: "next_id_drift", Severity: "error",
			Detail: fmt.Sprintf("next_id %d <= max task id %d — future id collision", cfg.NextID, maxID),
		})
	}

	if fix {
		if err := withProjectWriteLock(root, func() error {
			for i, f := range report.Findings {
				if !f.Fixable || (f.Check != "duplicate_section" && f.Check != "loose_list") {
					continue
				}
				if leftoverRel[f.File] {
					continue // the tracked copy of a ticket that is private here is left as git has it
				}
				heading := "## Log"
				if strings.Contains(f.Detail, "## Notes") {
					heading = "## Notes"
				}
				path := filepath.Join(root, f.File)
				// tightenSection is idempotent: it merges duplicates and
				// removes internal blanks in one rewrite, so a file carrying
				// both findings is fully repaired on the first call and the
				// second is a no-op — both findings are resolved either way.
				if _, err := tightenSection(path, heading); err != nil {
					return fmt.Errorf("fixing %s: %w", f.File, err)
				}
				report.Findings[i].Fixed = true
				report.Fixed++
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}

	severityRank := map[string]int{"error": 0, "warning": 1, "info": 2}
	sort.SliceStable(report.Findings, func(i, j int) bool {
		if report.Findings[i].Severity != report.Findings[j].Severity {
			return severityRank[report.Findings[i].Severity] < severityRank[report.Findings[j].Severity]
		}
		return report.Findings[i].File < report.Findings[j].File
	})
	return report, nil
}

// scaffoldPlaceholderMarkers are substrings that appear ONLY in an unfilled
// --ticket scaffold (the seeded prose and the self-documenting fill hints).
// A section still containing one has not been authored yet.
var scaffoldPlaceholderMarkers = []string{"fill me in", "fill with `pin", "add with `pin"}

// scaffoldUnfilledSections reports which of ## Problem / ## Approach /
// ## Acceptance still carry scaffold placeholder text. Only sections that
// exist are considered, so a non-ticket task reports nothing.
func scaffoldUnfilledSections(body string) []string {
	var unfilled []string
	for _, heading := range []string{"## Problem", "## Approach", "## Acceptance"} {
		_, section, _, found := splitSection(body, heading)
		if !found {
			continue
		}
		for _, marker := range scaffoldPlaceholderMarkers {
			if strings.Contains(section, marker) {
				unfilled = append(unfilled, strings.TrimPrefix(heading, "## "))
				break
			}
		}
	}
	return unfilled
}

func countHeadingLines(body, heading string) int {
	count := 0
	for _, line := range strings.Split(body, "\n") {
		if strings.TrimRight(line, " \t\r") == heading {
			count++
		}
	}
	return count
}

func firstH1(body string) string {
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "# ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "# "))
		}
	}
	return ""
}

// sectionHasInternalBlanks reports whether the given section's content has
// blank lines between its entries — the pre-1.3.2 loose-list emission.
func sectionHasInternalBlanks(body, heading string) bool {
	_, section, _, found := splitSection(body, heading)
	if !found {
		return false
	}
	lines := strings.Split(section, "\n")[1:] // drop the heading line
	seenContent := false
	pendingBlank := false
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			if seenContent {
				pendingBlank = true
			}
			continue
		}
		if pendingBlank {
			return true // blank line(s) between two content lines
		}
		seenContent = true
	}
	return false
}

// tightenSection rewrites all occurrences of the given heading into one
// tight section: duplicates merged, every entry preserved in encounter
// order, internal blank lines removed, placed where the first occurrence
// stood (keeping Notes before Log per pin's layout). Idempotent. The
// frontmatter block is preserved byte-for-byte — this is raw text surgery,
// not a parse/serialize roundtrip, so nothing else in the file changes.
func tightenSection(path, heading string) (bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	text := string(raw)

	fmEnd := 0
	if strings.HasPrefix(text, "---\n") {
		if end := strings.Index(text[4:], "\n---\n"); end != -1 {
			fmEnd = 4 + end + len("\n---\n")
		}
	}
	front, body := text[:fmEnd], text[fmEnd:]

	lines := strings.Split(body, "\n")
	inSection := false
	sectionCount := 0
	placeholder := -1
	var kept []string
	var entries []string
	for _, line := range lines {
		trimmed := strings.TrimRight(line, " \t\r")
		if trimmed == heading {
			inSection = true
			sectionCount++
			if placeholder == -1 {
				placeholder = len(kept)
				kept = append(kept, "") // merged section slots in here
			}
			continue
		}
		if inSection && strings.HasPrefix(trimmed, "## ") {
			inSection = false
		}
		if inSection {
			if strings.TrimSpace(line) != "" {
				entries = append(entries, strings.TrimRight(line, " \t\r"))
			}
			continue
		}
		kept = append(kept, line)
	}
	if sectionCount == 0 {
		return false, nil
	}

	// tight list on rewrite: repaired files converge to the 1.3.2 emission
	merged := heading + "\n\n" + strings.Join(entries, "\n")
	kept[placeholder] = merged
	for len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
		kept = kept[:len(kept)-1]
	}
	rebuilt := strings.Join(kept, "\n") + "\n"
	if rebuilt == body {
		return false, nil
	}

	tmp := path + ".doctor-tmp"
	if err := os.WriteFile(tmp, []byte(front+rebuilt), 0644); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return false, err
	}
	return true, nil
}

func printDoctorReport(report *doctorReport, fixed bool) {
	fixable := 0
	for _, f := range report.Findings {
		if f.Fixable {
			fixable++
		}
	}
	fmt.Printf("%d task files checked, %d findings", report.Files, len(report.Findings))
	if fixed {
		fmt.Printf(", %d fixed", report.Fixed)
	} else if fixable > 0 {
		fmt.Printf(" (%d fixable with --fix)", fixable)
	}
	fmt.Println()
	for _, f := range report.Findings {
		status := ""
		if f.Fixed {
			status = "  [fixed]"
		} else if f.Fixable && !fixed {
			status = "  [fixable]"
		}
		fmt.Printf("  %-9s %s  %s: %s%s\n", f.Severity, stripControl(f.File), f.Check, stripControl(f.Detail), status)
	}
	if len(report.Findings) == 0 {
		fmt.Println("  all clean")
	}
}

// legacyKeeper decides which of several tasks claiming one legacy number
// keeps it: the oldest, and between two of one age the lower key. The rule
// reads only what is in the files, so every checkout names the same keeper
// at every moment. (Which claimant is "on the default branch" was tried and
// dropped: it changes when a merge is pushed and fetched.)
func legacyKeeper(group []checkedTask) (checkedTask, string) {
	sorted := append([]checkedTask(nil), group...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if !sorted[i].tsk.CreatedAt.Equal(sorted[j].tsk.CreatedAt) {
			return sorted[i].tsk.CreatedAt.Before(sorted[j].tsk.CreatedAt)
		}
		return strings.ToLower(sorted[i].tsk.Key) < strings.ToLower(sorted[j].tsk.Key)
	})
	return sorted[0], "it is the older task"
}

// checkedTask is one task file as doctor read it.
type checkedTask struct {
	path string
	rel  string
	tsk  *task.Task
}

// legacyClaimGroups finds every legacy number claimed by more than one
// migrated task in the scope, each group with its keeper first.
func legacyClaimGroups(root string) [][]checkedTask {
	claims := map[int][]checkedTask{}
	for _, f := range listTaskFiles(root) {
		t, err := loadTask(f)
		if err != nil || !t.LocalNumber || t.LegacyID <= 0 {
			continue
		}
		rel, relErr := filepath.Rel(root, f)
		if relErr != nil {
			rel = f
		}
		claims[t.LegacyID] = append(claims[t.LegacyID], checkedTask{path: f, rel: rel, tsk: t})
	}
	nums := make([]int, 0, len(claims))
	for n, g := range claims {
		if len(g) > 1 {
			nums = append(nums, n)
		}
	}
	sort.Ints(nums)
	var groups [][]checkedTask
	for _, n := range nums {
		keeper, _ := legacyKeeper(claims[n])
		group := []checkedTask{keeper}
		for _, ct := range claims[n] {
			if ct.path != keeper.path {
				group = append(group, ct)
			}
		}
		groups = append(groups, group)
	}
	return groups
}

var (
	logAssigned = regexp.MustCompile(`: Assigned to (\S+)`)
	logCleared  = regexp.MustCompile(`: Assignee cleared`)
)

// assigneeByLog reads who the log says holds the ticket: the target of its
// last assignment line. Lines that share that line's timestamp count too
// (two claims merged in the same second can stand in either order), so the
// answer is a set; "" in it means the ticket was unassigned. ok is false
// when the log never mentions an assignment. The last line is the last in
// the file, not the one with the newest stamp: a clock that ran ahead on one
// machine must not make an old claim look current.
func assigneeByLog(body string) (who map[string]bool, ok bool) {
	type assignment struct {
		name string
		at   time.Time
	}
	var all []assignment
	for _, s := range splitBody(body) {
		if s.heading != "## Log" {
			continue
		}
		_, entries := splitEntries(s.text, false)
		for _, e := range entries {
			line := strings.SplitN(e.text, "\n", 2)[0]
			if m := mergeClashLine.FindStringSubmatch(line); m != nil && m[1] == "assignee" {
				name := m[3]
				if name == "none" {
					name = ""
				}
				all = append(all, assignment{name, e.at})
			} else if strings.Contains(line, ": Merge: ") || strings.Contains(line, ": "+mergeConfirmNote) {
				continue
			} else if m := logAssigned.FindStringSubmatch(line); m != nil {
				all = append(all, assignment{m[1], e.at})
			} else if logCleared.MatchString(line) {
				all = append(all, assignment{"", e.at})
			}
		}
	}
	if len(all) == 0 {
		return nil, false
	}
	last := all[len(all)-1]
	who = map[string]bool{}
	for _, a := range all {
		if a.at.Equal(last.at) {
			who[a.name] = true
		}
	}
	return who, true
}
