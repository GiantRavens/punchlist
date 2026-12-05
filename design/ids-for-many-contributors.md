# Tickets that travel with the repo

Status: design ratified 2026-11-30. Not built. Tracking task: pin #54.

## Guiding principle

**The plan lives where the work lives.** A ticket is a file beside the code it describes, so cloning
the repo gives you the work, the reasons and the proof of done. Every choice below follows from it.

Who it is for: people and agents who work in the repo. Who it is not for: someone who wants a hosted
board, reports or a web form. Strangers without a clone keep using GitHub Issues.

## The move

A pin ticket is a file in the repo, and the pull request is the collaboration protocol. A contributor
clones, runs `pin ls`, does the work, and their pull request carries the code change and the ticket
change in one diff. Pin builds no server, no sync and no permissions layer.

This is better than GitHub Issues for the work itself, not only lighter:

- Ticket state cannot drift from code state. A branch carries its own ticket changes, and merging the
  pull request is what closes the ticket.
- Review covers the work and the claim of done together: the acceptance boxes are ticked in the same
  diff as the code that ticks them, and CI can run `pin doctor` on it.
- People and agents use one surface: files, read at disk speed, offline, with no API or rate limit.

Putting tickets in the repo raises three questions. Each has one small answer.

| Question | Answer |
|---|---|
| Which tickets go public? | Location decides: `tasks/` is tracked, `tasks/private/` is ignored |
| Two people mint the same id | Every task is born with a short random key; integers are a local view |
| Two people do the same work | Claims land early; two edits to one ticket merge by structure |

## Private tickets: location decides

A ticket lives in exactly one place.

```text
tasks/
  k7f3qa-add-pin-next.md         tracked: travels with the repo
  private/
    m2x9tb-call-the-lawyer.md    git-ignored: never leaves this machine by git
.punchlist/
  config.yaml                    tracked: states and policy (the next_id counter leaves it)
  collab.yaml                    tracked: keys_since, sharing, default_visibility, min_pin
  local/                         git-ignored: number index, claims cache
.trash/                          git-ignored: a deleted private ticket lands here
```

- `pin share ID` moves a ticket from `tasks/private/` to `tasks/`. `pin private ID` moves it back.
  There is no copy, no publication step and no second version to keep in step.
- A scope's `default_visibility` (in `.punchlist/collab.yaml`) says where a new ticket is born:
  `private` or `shared`. `pin todo --private` and `pin todo --shared` override it. The MCP `punchlist_create` takes
  the same field, because it shells out to pin (pin #20).
- Turning sharing on never exposes an old ticket. `pin share --init` (dry run with `--dry-run`) moves
  every existing ticket into `tasks/private/`, writes the ignore lines (private folder, local state,
  the write lock, the trash), turns keys on, and stops. The captain then shares tickets by name.
- Sharing moves the whole file, so a ticket's earlier notes and log go with it. `pin share` says so.
- A shared ticket may not depend on a private one. `pin share` refuses and names the dependency.
- Pin already finds tasks in subfolders of `tasks/` (the recursive walk from pin #15), so a private
  ticket shows in `pin ls` beside the shared ones, marked private.

Where the holding back happens, in order:

1. **Git ignore** does the daily work. A private ticket is never a candidate for a commit.
2. **A pre-commit hook** (`pin hooks install`) runs `pin doctor --staged` and refuses a commit whose
   index holds anything under a pin scope's `tasks/private/`, `.punchlist/local/` or `.trash/`. An
   existing hook is kept and run first. This catches `git add -f` and a
   file that was tracked before it was made private. It reads the staged content, not the working tree.
3. **CI** runs the same check on the pull request, for contributors who did not install the hook.

The MCP is not a gate. It is how an agent reads and writes tickets on one machine; nothing becomes
public through it. Git is the only door out, so the gate sits on git.

Two limits to state plainly. A hook can be skipped, so it is a guard against accidents, not against
intent. And sharing cannot be undone: `pin private` on a ticket that was pushed stops future changes
from leaving, but every clone and the history keep what was already there. `pin private` says so.

### What a shared ticket holds

Location answers where a ticket lies. It does not answer what is in it, and `pin share` moves the
whole history. Raised by the captain, 2026-11-30 (pin #66, pin #67).

- **A credential does not belong in a ticket, private or shared.** A ticket names where the
  credential lives (the vault path, the secret's name). Private is not a safe: a private ticket is
  one `pin share` from leaving, and it syncs between one person's machines in plain text.
- **pin checks at the door, by content.** `pin share` scans the ticket and refuses on a hit, naming
  the line and the kind and never printing the text. `pin doctor --staged` runs the same patterns
  over the ticket blobs in the index, which covers what `pin share` cannot see: a credential added
  after the share, a ticket born shared, and one that arrives by a merge (`pin hooks install` writes
  `pre-merge-commit` too). Run by hand or in CI with nothing pending, it audits every tracked ticket.
- **A private key is its block.** Everything from the header to the END line is withheld and
  fingerprinted together, so allowing a header quoted in prose never allows a key under it.
- **The pattern list is short and high-confidence**: key headers and tokens with a fixed shape. A
  scan that cries wolf teaches people to override without reading. pin is not a general secret
  scanner and says so; gitleaks chains through `pre-commit.local` for wider coverage.
- **The override is per ticket and per text.** `pin share ID --allow-flagged` stores a fingerprint
  of each allowed match in the ticket (`scan_allow`), so the guard honours it from the blob alone and
  a credential added later is a new question. The override is logged with its actor.
- **Sensitive but not secret** (a bucket name, an internal host, a customer name) goes in a private
  note on a shared ticket, kept in a sidecar under `tasks/private/` (pin #67).

## Identity: a key is the shared name; integers are local

Two parties who cannot see each other cannot agree on the next integer. git-bug and beads (0.20.1)
reached the same conclusion and moved to short hash ids.

1. **Every task is born with a key.** `key:` in the frontmatter: a random 6-character base32 string
   whose first character is always a letter (about 872 million values), minted with no lock, counter
   or network, and never changed. It is checked against every key on disk at mint. With 50 unmerged
   tasks in flight the chance of any collision is about 1 in 712,000. The leading letter means a key,
   and any prefix of one, can never be read as a number.
2. **The repo speaks in keys.** Files are named `<key>-<slug>.md`. Commit trailers, pull request text,
   `depends_on` and cross-scope links (`scope#k7f3qa`) use the key. An unambiguous prefix of four or
   more characters works wherever only a reference can appear (`pin show`, `pin note`, `pin pri`).
   The state commands and `pin tag` also take plain words, so there a prefix could be a word: they
   need the full key and refuse a prefix that matches a task.
   `pin ls` orders by `created_at`, so the list still reads oldest to newest.
3. **Integers are a local view.** A scope opts in with `pin keys local` (`pin share --init` does it
   too); until then it keeps shared numbers and nothing changes. Each checkout numbers tasks as it
   first sees them and keeps the map in `.punchlist/local/index` (`number key` lines, git-ignored). `pin todo` prints "Created task 94 (k7f3qa)" and `pin done 94` still
   works at that desk. Numbers only grow and are never reused.
4. **A commit-msg hook** rewrites a local number in a `Pin:` trailer to its key, so a number never
   leaks into shared history.

### What the public repo shows

No integers for new tasks. A visitor on GitHub sees `tasks/k7f3qa-add-pin-next.md`, a commit says
`Pin: k7f3qa`, and a pull request diff shows that file changing.

### Are there two task 93s?

| Case | What exists | What "93" means |
|---|---|---|
| A task numbered before the cutover | One file, with its new key and `legacy_id: 93` committed in it | The same task for everyone, forever |
| A task created after the cutover | One file, key only; no number in the repo | Whatever each checkout's index says; my 94 may be your 97 |
| Two old-style files both numbered 93 arrive by merging an old branch | Two files with different keys | The one on the default branch keeps `legacy_id: 93`; the other keeps only its key |

So a number below the cutover is shared and frozen, and a number above it is private to a checkout.
The repo never holds two claims to one number.

### Primacy

One rule covers every case: **the default branch is the truth, and a branch is a proposal.**

- A key collision (two unmerged tasks drew the same key): the task already on the default branch keeps
  the key; the incoming one gains a character. `pin doctor` finds it.
- A legacy number collision: the default branch keeps the number, as in the table above.
- Two edits to one ticket: see the merge below.

## Two people, one ticket

**Claim early.** `pin begun` is a one-line state change on the ticket file. Make it land before the
work starts:

- With push access, push the claim to the default branch. If someone else pushed first, git rejects
  the push, and the pull shows the ticket is taken.
- From a fork, open a draft pull request. The pull request is the claim.
- When `gh` is present, `pin ls` marks tickets that an open pull request touches. Git holds the record;
  GitHub shows who is active. Without `gh`, nothing breaks.
- Worktrees on one machine share a git directory, so pin writes a claim file there and every agent
  worktree sees it at once.

Claims are advisory. Pin does not promise a lock.

**Merge by structure.** Every pin mutation appends to `## Log` and changes `updated_at`, so two
branches touching one ticket conflict under plain git nearly every time. Pin merges a ticket by its
parts:

- `## Log` and notes: union, sorted by timestamp. Nothing anyone wrote is dropped.
- Acceptance items: matched by text; a tick from either side stands; new items from both are kept.
- Scalar fields (`state`, `priority`, `due`, `title`): if one side changed it, that change stands. If
  both did, the later log timestamp wins and the loser is written into the log. A clash that involves
  DONE stays listed by `pin doctor` until someone confirms it.
- Body prose: a real conflict if both rewrote one section; git's markers stay in that section.

The merge is one function over base, ours and theirs, reached two ways: a git merge driver (installed
by `pin hooks install`), and `pin resolve`, which repairs a ticket that already has conflict markers.
A fresh clone has no driver, so `pin resolve` is what makes the merge work without setup.

**Say who.** Each log line ends with its actor, `[by skip@futhark]` or `[by agent:claude@mjolnir]`,
so an overruled change names its author. The actor trails the message so the head of the line, which
the MCP server, the bridge and older pins parse, is unchanged. `PIN_ACTOR` overrides it, which is how
a shared repo avoids publishing a hostname.

## Who may change or accept a ticket

Pin enforces nothing. The merge is the permission: anyone may edit a ticket file on their own branch,
and the edit counts only when someone with the right to merge puts it on the default branch. The repo
owner can always overrule, because the owner controls that merge.

- **Accepting.** A contributor's pull request sets the ticket to DONE beside the code. Merging it is
  the acceptance. A repo that wants the two steps visible has the contributor set FOLLOWUP (alias
  CONFIRM, already a pin state) and the maintainer set DONE.
- **Requiring the owner's eye.** A CODEOWNERS line on `tasks/` plus branch protection makes GitHub
  require the owner's review for any ticket change. That is GitHub's feature, used as it stands.
- **Audit.** The actor on each log line records who changed what.
- **Several people with push access** who must not change each other's tickets is the one case this
  does not cover. It is a team agreement first; a CI rule (`pin guard`) is the fallback, and is not
  built until a repo shows the need.

## Assignee, milestones and bulk changes

- **`assignee:`** is a new scalar field, set by `pin begun` to the actor and settable by hand
  (`pin assign ID who`). It is what a claim writes.
- **A milestone is a tag** with a prefix (`ms:1.4`), so `pin ls --tag ms:1.4` and the bulk form
  `pin tag 12 15 19 ms:1.4` work today. A milestone that needs a date or a description is itself a
  ticket, and its members list it in `depends_on`. A dedicated `milestone:` field waits for evidence.
- **Tags merge as a set**: an add or a remove from either side stands.
- **A bulk change** (retag forty tickets, reassign a milestone) is one commit touching many files. It
  is safe against branches in flight because the merge is structural: a field only one side changed
  never conflicts. Bulk forms of the other commands (`pin assign`, `pin pri`, state changes over many
  ids) are checked and added where missing.

## Features taken from other trackers, none needing a server

With more than one author, "what changed" and "what is mine" stop being things one person already
knows. These five close that gap. Estimates, burndown, voting and custom workflow engines are left
out: they are where the weight comes from.

| Feature | Borrowed from | Pin form |
|---|---|---|
| Change feed | Issue notifications | After a pull, `pin events --since` lists tickets that changed, were assigned to you or became unblocked (pin #23). The stand-in for notifications |
| Next best task | beads, Linear | `pin next` returns one ready ticket and the reason (pin #22) |
| Triage inbox | Linear | A ticket created by an outside contributor arrives in a PROPOSED state until a maintainer accepts it into the backlog. The maintainer gates what enters, not who may edit |
| Read-only board | Trello, GitHub Projects | CI renders the shared tickets to a static page, so someone without pin sees status. Nothing generated is committed |
| Provenance link | beads | A ticket found while working another records it (`from: <key>`), so an agent's side discoveries stay traceable |

The comparisons are from general knowledge, not a fresh look at those tools' current releases. Check
them through `improve` before any of this is quoted in the README or a launch post.

## GitHub Issues

Checked 2026-11-30: GiantRavens has 21 public repos, no issue ever filed, and no human outside
contributor. So Issues is the front door for people without a clone, and nothing more:

- An issue becomes a pin ticket only when the captain pulls it in. It carries `external_refs: gh#N`.
  GitHub owns that issue's number, open or closed state and permissions; pin holds the working copy.
- Nothing syncs back by itself. Posting a note as a comment is an explicit command.
- Pin does not rebuild notifications, permissions or assignment. `pin guard` is not built.

The bridge is built when a repo has someone knocking, not before.

## Existing tasks

The roughly 5,000 numbered tasks keep their numbers as `legacy_id`, resolvable forever, so "pin 93" in
old commits, logs and memory still answers. `pin keys --apply`, run per scope, adds keys, renames files,
rewrites `depends_on` to keys, and seeds the local index from the legacy numbers. A scope that never
turns sharing on keeps its flat `tasks/` folder and sees no change beyond the key.

As built (pin #59): the dry run is `pin keys --plan`, since bare `pin keys` already reports the scope's
state. The key of an existing task is derived from its number and creation time, not drawn, and the
migration writes no log line and no timestamp. So the same scope migrated on two branches or two
machines comes out byte for byte the same, and the merge is clean; random keys would have produced a
rename conflict on every task. `--keys-only` is the half step for version skew: keys and `legacy_id`
in place, file names and `id:` untouched. When two migrated tasks claim one legacy number the older
keeps it. "The default-branch task keeps it" was the first rule and did not survive review: which
claimant is on the default branch changes when a merge is pushed, and a rule must give every checkout
the same answer at every moment.

## Risks to settle in the build

- **Version skew.** Found while building pin #56: pin 1.3.10 reads a keyed scope cleanly but drops
  every frontmatter and config field it does not know when it rewrites a file, so it strips keys and
  would strip a visibility default. What 1.4.0 does about it: collaboration settings live in
  `.punchlist/collab.yaml`, which older pins never touch; tasks and config now keep unknown fields;
  keys are a per-scope switch (`pin keys on`, on for new scopes); `min_pin` makes pins from 1.4.0 on
  refuse to write a scope that needs a newer one; and `pin doctor` reports `key_missing` when an
  older pin has written here. A 1.3.x pin cannot be made to refuse, so the rule stands: upgrade every
  host that writes a scope before turning keys or sharing on. Files are renamed only after that.
- **`depends_on` was not widened.** It stays a list of integers holding shared numbers; a dependency
  on a keyed task goes in a new `depends_on_keys` list, and `--json` gives every dependency as a
  number. So there is no schema break. Traced 2026-11-30: nothing outside the CLI reads `depends_on`.
- **Direct readers of task files.** 31 readers were traced. pin, its `--json`, the MCP server and
  `bridge_board.py` handle key-named files. Nine tools elsewhere in the notebook parse file names or
  frontmatter `id:` themselves and would break or degrade in a scope that opts in; they are listed,
  with the fix, in notebook#326. No scope they sweep should opt in before that closes.
- **One writer.** `mcp/server.py` still has its own task writer (pin #20). Finish that first, or key
  logic is written twice.

## Decisions (ratified by the captain, 2026-11-30)

1. Local numbers are per person. The index stays out of git but Syncthing carries it, so futhark and
   mjolnir agree on what 94 means. (pin #58)
2. Legacy files are renamed to `<key>-<slug>.md` in the migration, once version skew is closed.
   (pin #59)
3. `Closes-Pin` in a commit merged to the default branch closes the ticket. (pin #62)
4. This repo's `default_visibility` once shared is `private`: tickets are shared by name. (pin #57)

## Build order

Built 2026-11-30, uncommitted, for release as 1.4.0:

1. pin #20: the MCP writes only through pin. Done.
2. pin #56: `key:` at birth; resolve by number, key or prefix; actor on log lines. Done.
3. pin #57: `tasks/private/`, `default_visibility`, `pin share`, `pin private`, `pin share --init`,
   and `pin doctor --staged` with the pre-commit hook. Done.
4. pin #58: the local index; key-named files for new tasks; dependencies by key. Done.
5. pin #66: refuse to share a ticket that holds a credential (scan at `pin share` and in the guard).
   Built: `cmd/secrets.go`; override `pin share ID --allow-flagged`, kept as `scan_allow` fingerprints.

6. pin #59: `pin keys --plan` / `--apply`, with `legacy_id`. Built: `cmd/migrate.go`. Two phases
   (`--keys-only` stops after the first, which older pins still read); keys for old tasks are
   derived, so independent migrations converge. Run per scope, `pin doctor` clean after each, once
   notebook#326 has closed for that scope.

7. pin #60: the structural merge. Built: `cmd/merge.go` (`mergeTicket`), `cmd/resolve.go` (the
   driver `pin merge-file` and `pin resolve`). The result is symmetric: no side is favoured, and a
   field both sides changed goes to whoever changed that field later, by the log. Parts only one
   side changed are carried over exactly, and a file that is not a well-formed ticket is left to
   git. The driver and its routing are the clone's own settings; nothing tracked is written.

8. pin #62: commit trailers. Built: `cmd/trailers.go`. A commit-msg hook rewrites numbers to keys,
   `pin log` lists citing commits, and `Closes-Pin` closes the ticket when the commit lands on the
   default branch (post-commit and post-merge hooks, or `pin close-merged` by hand).

9. pin #61: assignee. Built: `cmd/assign.go`. `pin begun` claims, `pin assign` sets, `pin ls` filters;
   a claim made on two branches merges to the later one and `pin doctor` lists it.

10. pin #67: private notes on a shared ticket. Built: `cmd/private_notes.go`; the notes file is
    `tasks/private/notes/<key>.notes`.

11. pin #68: the credential scan at write time. Built: `cmd/secret_guard.go`.

12. Awareness. Built: `pin events` (pin #23, `cmd/events.go`), by the clock with `--since` and by what
    a pull brought with `--rev`; `pin next` (pin #22, `cmd/next.go`), with `--begin` to pick and claim
    in one locked step.

13. pin #63: triage and provenance. Built: `cmd/triage.go`. PROPOSED is a built-in state; `pin triage`
    names maintainers and lists the queue; `from:` on create, shown by `pin show` and `pin deps`.

14. pin #71: the forge. Built: `cmd/mergeable.go`. Found by `scripts/e2e_collab.py --github` on
    2026-12-01: GitHub's merge runs on its servers, where no clone's driver exists, so two pull
    requests that change one ticket conflict once the first merges. Options weighed:
    - A tracked `.gitattributes` with git's built-in `union` driver. Tried: GitHub ignores it (the
      merge button refused with "merge conflicts"). It would also have doubled `updated_at` and any
      field both sides set. Rejected on evidence.
    - A file format with nothing two sides both rewrite (no stored `updated_at`, one file per note).
      Two appends at one place still conflict in a three-way text merge, so only one file per entry
      would do it. Too large a change to the format for what it buys. Rejected.
    - A CI job that merges the default branch into each conflicted pull request with pin installed
      and pushes. Works only for branches in the same repo, not forks, and needs a released binary
      on the runner. Left for evidence that the local step is not enough (pin #64's list).
    - Say so early and name the local fix. Chosen: `pin mergeable` lists the tickets both sides
      changed, the `pre-push` hook prints it as a warning, and `git merge origin/main` in a clone
      with the driver settles them. The e2e scenario `pr-two-on-one-ticket` runs the whole flow
      against GitHub.

Still to build:

15. On evidence only (pin #64): the static board in CI, the worktree claim file and `gh` markers, then
    the Issues bridge.

Outside this repo: notebook#326, the direct readers of task files, before any notebook scope opts in.
