```
  o
+--\----+
|   \   |
| punch |
|  list |
+-------+
```

# punchlist

A lightweight, local, markdown-native task and ticket system for humans and AI agents — persistent task memory that survives the session. No database, no app, no account required.

![pin ls and a raw task file: acceptance criteria, agent notes, and a timestamped log — all plain markdown](docs/images/punchlist-demo.png)

## Why punchlist?

Most task tools are apps: databases behind a UI, locked to a service, requiring context-switches away from your work. GitHub Issues are powerful but heavy — and don't travel with your local project. Plain text files are too loose to query or automate.

Punchlist sits in the middle: **every task is a plain markdown file with YAML frontmatter**, committed alongside your code, editable in any text editor, queryable with `--json`, and legible to both humans and AI agents without translation.

- **No database.** Tasks are `.md` files in a `tasks/` folder.
- **No app.** Open any task in nvim, VS Code, Obsidian, or anything else.
- **No lock-in.** Plain markdown and YAML. If you stop using `pin`, your files are still there.
- **Travels with your project.** Commit your tasks alongside your code.

---

## Task memory and telemetry for AI agents

LLM coding agents have no memory: their internal task lists vanish when the session ends, and re-reading a whole backlog into context is expensive. Punchlist is built to be the persistent, token-efficient layer between the two:

- **Survives the session.** Tasks are files. An agent that files its work in punchlist hands the next session — or the human — a complete, current picture instead of nothing.
- **Token-efficient reads.** Listing is metadata-first: `pin ls --json` returns frontmatter only, roughly 500 tokens for 600 tasks over the MCP server. Full bodies load one task at a time with `pin show --json`, only when needed.
- **Telemetry, not just state.** Every state, priority, and tag change appends a timestamped entry to the task's `## Log` — an audit trail either species can replay to answer "what happened while I was gone." Notes (`pin note`) capture decisions in place.
- **Verifiable completion.** `## Acceptance` checkboxes are structured criteria: an agent ticks them with `pin check` as it works, a human audits them before closing. `depends:` wiring plus `pin ls --ready` gives agents a planning surface — what is actually unblocked right now.
- **A substrate that checks itself.** `pin doctor --json` machine-verifies every task file — states, sections, ids, dependencies, timestamps — with stable check names and lint-style exit codes, so health monitoring can be automated. `--fix` repairs the mechanically safe classes.
- **One surface for both species.** Humans get the TUI, `$EDITOR`, and clean markdown that renders properly on the web; agents get JSON, the MCP server, and the `AGENTS.md` convention. Same files, no translation layer — agent work is visible to humans, human corrections are visible to agents.

---

## Install

```bash
brew install giantravens/tap/punchlist    # installs the `pin` CLI
brew upgrade punchlist                    # get new releases later
```

Shell completions for bash and zsh are installed automatically. To build from source instead: `./scripts/install_binary.sh` (or `BINDIR=/some/bin ./scripts/install_binary.sh` for a custom, sudo-free location).

---

## Quick start

```bash
pin init                              # initialize and declare any folder as a punchlist scope
pin "write release plan" pri:1        # create a task (defaults to TODO)
pin ls                                # list all tasks
pin browse                            # interactive TUI browser
```

---

## Creating tasks

The `pin` command grammar is natural and tolerant. State is optional; if omitted, the task defaults to TODO.

One bare word is the exception: `pin lst` is taken for a mistyped command and refused, with the nearest command where there is one (`pin ls`) and the way to make the task anyway (`pin todo lst`). `pin help` prints help.

```bash
pin "write outline"
pin todo "draft messaging brief" pri:1
pin todo "send pr draft" by:2026-01-15
pin todo "ship notes" by:tomorrow
pin todo "review plan" by:friday
pin todo "write release plan" pri:1 by:2026-01-09 tags:{launch,pr}
pin todo "Deploy to prod" depends:3,4 pri:1
pin done "shipped quick fix for onboarding typo"
pin begun "triage the backlog"
pin block "waiting on vendor response"
pin todo ../work "queue follow-up"    # create in another project folder
```

Each task gets a numbered markdown file (`tasks/001-write-outline.md`) with YAML frontmatter and a body you can freely edit.

**Scope:** Each initialized folder has its own independent task list. Use an explicit path to target a different project:

```bash
pin ls ../work                        # list tasks in another project
pin todo ../work "queue follow-up"    # create a task in a specific project
```

`pin` walks up from the current directory to find the nearest `.punchlist/` folder, so it's usually correct — but worth checking when working across sibling projects.

---

### Priority: P1 to P4

| Rank | Meaning |
|---|---|
| P1 | show stopper |
| P2 | expected |
| P3 | important |
| P4 | nice to have |

```bash
pin todo "fix the release build" pri:p1   # pri:1 means the same
pin pri 12 p2                             # rank an existing task
pin pri 12 none                           # clear it
pin ls --unscreened                       # open tasks nobody has ranked
```

A task with no priority is unscreened: nobody has decided how much it matters. In the file the rank is a plain number, `priority: 1`.

### Components

```bash
pin todo "sweep exits zero" comp:forge/kernel
pin component 12 13 forge/kernel   # none clears
pin ls --component forge           # everything under forge
pin components                     # counts and owner per component
```

A component is a path that says whose area a task is in. Name owners under `components:` in `.punchlist/config.yaml` (`forge/kernel: agent:kernel`) and a task filed there starts assigned to its owner.

### Having work checked: VERIFY

```bash
pin fixed 12                          # I did the work; someone else, please check
pin ls --to-verify                    # what is waiting for me to check
pin verified 12                       # checked, close it
pin reopen 12 "still fails on empty"  # send it back with the reason
```

This step is off until a scope lists a VERIFY state in its config; `pin fixed --help` shows the lines. The one who did the work cannot verify it. They can still `pin done` it, and the log says it was closed unverified. Every task records who filed it as `originator:`.

### Duplicates and milestones

```bash
pin dupe 14 of 9                  # close 14 as a duplicate of 9
pin show 9                        # lists its duplicates and their count
pin todo "write the docs" ms:1.5.0
pin milestone 12 13 1.5.0         # set it on existing tasks (none clears)
pin ls --milestone 1.5.0
pin milestones                    # open, closed, unscreened and share done, per milestone
```

A milestone is a target many tasks share: a version, a date or an event. It is not a state.

### How a task ended: resolution

```bash
pin done 12                        # resolution: changed
pin done 12 as:already-satisfied   # other work had already done it
pin notdo 12 as:not-to-be-fixed    # a decision not to do it (as:ntbf)
pin notdo 12 as:duplicate          # another task covers it (as:dupe)
pin notdo 12 as:aged-out           # closed by a rule because nobody touched it
```

The others are `behaves-correctly`, `cannot-reproduce`, `insufficient-information` and `third-party`. The reason is one line in the file, `resolution: aged-out`, and reopening the task clears it. `pin notdo` with no reason is refused. A scope that does not want to be asked sets `require_resolution: false` in `.punchlist/config.yaml`.

## Listing, searching, and inspecting tasks

```bash
pin ls                        # open tasks, grouped by state
pin ls all                    # closed and deferred tasks too
pin ls todo                   # filter by state
pin ls todo --tag launch      # filter by tag
pin ls --order id             # sort by id instead of state
pin ls todo --chunk 10        # show first 10 matches
pin ls todo --chunk 10 --page 2
pin ls todo --by-priority
pin ls todo --by-date-reverse
pin search "release"          # full-text search across title, body, frontmatter
pin show 12                   # full task detail
```

### Deferred and stale tickets

`pin ls` leaves out closed and deferred tickets and says how many of each. `pin ls --deferred` includes the deferred ones, `pin ls all` (or `--all`) includes everything, naming a state such as `pin ls done` lists that state, and `pin ls --json` always returns every ticket. `pin defer ID "why it waits"` parks a ticket and records the reason. `pin stale` lists open tickets with no change of state for too long. `pin reaffirm ID -m "why"` records that one is still wanted and restarts its clock.

### Machine-readable JSON output

All read commands support `--json` for use in scripts and AI pipelines:

```bash
pin ls --json
pin ls todo --json
pin show --json 12
pin search --json "keyword"
pin ls --ready --json | jq '.[].id'     # every task whose dependencies are done
pin next --json | jq '.task.id'         # the one to work on now (see below)
```

`pin ls --json` returns a task array without body. `pin show --json` includes the full body, metadata, and acceptance criteria.

A failed `--json` command still exits non-zero and still explains itself on stderr. It also prints one JSON object on stdout, so a script can branch on the code instead of reading the sentence:

```json
{"error": {"code": "not_found", "message": "Error finding task: task with ID 99 not found"}}
```

The codes are `usage` (the command line was refused), `no_project`, `not_found`, `ambiguous`, `conflict` (a sync conflict copy is beside the task), `busy` (another `pin` holds the write lock, so try again) and `error` for anything else. `pin doctor --json` and `pin mergeable --json` still exit 1 with their normal answer when they find something.

### What to work on — pin next

`pin next` picks the single best ticket to work on and says what decided it, so the policy is the tool's and not each script's.

```bash
pin next                 # the pick, and why
pin next --json          # {task, reason, factors, ready, skipped, begun}; task is null when nothing is ready
pin next --begin         # start something new: pick it, move it to BEGUN and assign it to you, in one locked step
pin next --new           # pass over work in progress: something to start
pin next --tag launch    # only among tickets with this tag
pin next --any           # also consider tickets someone else holds
```

A ticket can be picked when its state is TODO or BEGUN, every ticket it depends on is DONE, and nobody else holds it. Among those: a ticket already in progress comes first, then an overdue one (most overdue first), then priority (1 first; no priority comes after every number), then the nearer due date, then the ticket more others are waiting on, then the older one. `reason` reads like "Overdue by 3 days; priority 1; 2 tickets wait on it." and `skipped` counts what was passed over and why. A due date names a day, so a ticket is overdue from the day after. "Yours" is your name on any host.

`--begin` always starts something new: it passes over work in progress, and choosing and claiming happen under the scope's write lock, so several agents asking at once each get a different ticket, even when they share one name (as agents on one machine do). `--any` ranks someone else's work in progress like any other ticket, and `--begin` never takes a ticket that is in progress. States are read by what they mean, so a scope that calls its in-progress state STARTED or its finished one SHIPPED works the same.

### What changed — pin events

`pin events` lists what happened across every ticket in the scope, oldest first, one line per event. Nothing is recorded for it: each ticket already keeps a stamped `## Log`, and an event is one of those lines read back and given a kind.

```bash
pin events                         # the last 24 hours
pin events --since 3d              # also 90m, 36h, 2w, today, yesterday, 2026-12-01, an RFC 3339 stamp
pin events --rev ORIG_HEAD         # after a pull: what the pull brought, whenever it was written
pin events --since today --others  # what everyone else did today
pin events --mine --kind assigned,unblocked
pin events --json | jq '.events[] | select(.kind == "state" and .to == "DONE")'
```

`--since` goes by the clock. `--rev` goes by what arrived: it compares the tickets with a git commit and lists every line they hold now that they did not hold then, so a colleague's change made last week and pulled today shows up. Private tickets are left out of `--rev`, since git never held them.

Kinds: `created`, `state`, `priority`, `due`, `assigned`, `note`, `shared`, `closed` (by a `Closes-Pin` commit), `merge`, `log` (any other log line), and three that no log line records: `unblocked` (a ticket whose last open dependency was finished in the window), `edited` (the ticket changed and no line says how: a tag, a dependency, an edit by hand) and `removed` (with `--rev`: there at that commit, gone now). Filters: `--kind a,b`, `--by NAME`, `--others`, `--mine`, `--limit N`.

`--json` prints `{since, rev, until, count, events}`; each event has `time`, `id`, `key`, `title`, `kind`, `actor`, `message`, `from` and `to` where the change has two values, and the ticket's current `state` and `assignee`.

---

## Task states

States are fully configurable. Default states from `pin init`:

| State | Aliases | Browse hotkey |
|---|---|---|
| `TODO` | todo | `t` |
| `BEGUN` | begun, started, inprogress | `s` |
| `BLOCKED` | blocked, block | `b` |
| `PROPOSED` | proposed, propose | `p` |
| `DEFER` | defer | `z` |
| `NOTDO` | notdo | `x` |
| `DONE` | done, complete, completed | `d` |

A scope can add its own states under `states:` in `.punchlist/config.yaml`. FOLLOWUP was a default until 1.4 and scopes made before then still list it; to add it to a new scope, run `pin followup --help` for the three lines.

Existing projects whose `config.yaml` spells out `states:` keep their configured hotkeys. A configured hotkey that collides with a browse navigation key (e.g. the old default `l` for DEFER, now next-task) is shadowed — navigation wins and the hotkey is dropped from the browse help line. Update the `tui_hotkey:` entries in your config to adopt the new scheme.

Change state with any state token:

```bash
pin start 12
pin done 12
pin block 12
pin todo 12
pin REDLIGHT 12           # any custom state token works
pin begun "triage the backlog"    # state + new task title creates a task in that state
```

Add or rename states by editing `states:` in `.punchlist/config.yaml`. All commands respect the configured ordering.

---

## Browse

```bash
pin browse
pin browse todo
```

`pin browse` opens a keyboard-driven TUI viewer with vim-respecting keys. On a terminal 100 columns or wider, the task list sits beside the task you are reading, with your place in it (`4 of 31`); `o` hides it, and narrower terminals show one task at a time.

| Key | Action |
|---|---|
| `h` / `l` (or `←`/`→`, `space`) | previous / next task |
| `j` / `k` (or `↑`/`↓`, mouse wheel) | scroll task body down / up |
| `pgup`/`pgdn`, `ctrl+u`/`ctrl+d`, `home`/`end` | page / jump within body |
| `tab` / `shift+tab` | jump to the head of the next / previous state group |
| `gg` / `G` | first / last task |
| `o` | hide or show the task list |
| `/` | filter tasks (title, state, tags, body); `esc` clears |
| state hotkeys (`t`,`s`,`b`,`z`,`x`,`d`, and any a scope adds) | set state and advance — uppercase also works (`B` = blocked) |
| `n` | create a new task — input accepts the pin grammar (`fix the thing pri:1 tags:{x}`, leading state token ok) |
| `N` | add a note to the current task |
| `e` | open in `$EDITOR` |
| `1`–`9`, `0` | set priority: `1` to `4` are P1 to P4 (0 = 10) |
| `q` / `ctrl+c` | quit |

When a state hotkey is used, the state is applied and the cursor advances to the next task. Mouse wheel scrolling is on by default (hold Shift to select text in the terminal; in tmux, wheel pass-through requires `set -g mouse on`).
When a state hotkey is used in browse, the state is applied and the cursor advances to the next task.

---

## Task details

```bash
pin note 12 "call vendor and confirm timeline"    # append a note
pin tag 12 15 "today, blocked"                    # add (merge) tags to one or more tasks
pin tag set 12 "{launch,pr}"                      # replace a task's tags with exactly these
pin tag rm 12 "{blocked}"                         # remove the given tags (idempotent)
pin due 12 "next tuesday"                         # set or change due date
pin due 12 2026-01-15
pin retitle 12 "Stream the importer"               # new title: frontmatter, heading and file name (a shared ticket keeps its file name)
pin edit 12                                       # open in $EDITOR
```

Several fields at once, all or nothing:

```bash
pin set 12 --state begun --pri 1 --add-tag launch --note "picked up after the outage"
pin set 12 --due "next friday" --assign carol --rm-tag blocked
pin set 12 --tags "" --unassign                   # clear the tags and the assignee
```

`pin set` checks every value before it writes anything, takes the write lock once and writes the ticket once. If one value is refused (an unknown state, a priority out of range, a note the credential scan stops), nothing changes and the error names the field (the credential scan names the line it stopped at). The log gets the same line per field that the single commands write. `--private-note` adds a note kept off the ticket. This is what the MCP's `punchlist_update` runs.

### Multiple task selection

```bash
pin done 2 3 6-9
pin del "[2-3, 7]"     # quote brackets in zsh to avoid glob expansion
```

---

## Health checking — pin doctor

Task files are plain markdown, which means hand edits, LLM sessions, migrations, and typo'd commands can leave files that parse cleanly but are semantically wrong. `pin doctor` audits the whole scope:

```bash
pin doctor              # report: unknown states, duplicated sections, duplicate ids,
                        # dangling deps, title/H1 divergence, next_id drift, ...
pin doctor --json       # stable check names, for scripts and sensors
pin doctor --fix        # apply only mechanically safe repairs (merge duplicated
                        # Log/Notes sections, preserving every entry)
```

Judgment-shaped findings (an unknown state that might be intentional, a diverged title) are always report-only — fix those with normal pin commands (`pin todo 46`, `pin title 46 "..."`).

Exit status is lint-style: `0` when the scope is clean (or `--fix` repaired everything), `1` when findings remain — so `pin doctor && deploy`-style gating and sensor scripts work without parsing output.

---

## AI agent workflow

Punchlist is designed as a first-class AI agent substrate: structured enough to be queried and automated, simple enough to edit by hand.

### Task metadata — provenance and context

Capture where a task came from, who assigned it, and to whom:

```bash
pin meta 1 source=standup-2026-02-27 from=alice to=bob
pin meta 1                      # display all metadata
pin meta 1 from=                # delete a key (empty value)
pin show --json 1 | jq .meta   # read in JSON
```

Metadata lives in `meta:` YAML frontmatter — invisible to human users who don't need it, fully accessible to agents that do.

### Acceptance criteria

Structured checkboxes from a `## Acceptance` section in the task body:

```bash
pin acceptance 1       # list criteria with indices (alias: pin checks)
pin acceptance add 1 "Tests pass"   # append a new criterion (creates the section if missing)
pin acceptance set 1 2 "Tests pass on CI"   # edit item 2's text (keeps its checked state)
pin acceptance rm 1 2  # remove item 2 (alias: remove)
pin check 1 2          # toggle item 2 checked/unchecked
pin show --json 1 | jq .acceptance    # structured array: text, checked, index
```

### Notes

Timestamped notes in the `## Notes` section — a running log of decisions and context:

```bash
pin note 1 "called vendor; waiting on timeline"   # append a note
pin note ls 1          # list notes with indices (alias: list)
pin note rm 1 2        # remove note 2 (alias: remove)
```

### Tickets filled at creation

A plain `pin todo "title"` stays a one-line todo. When a task needs a real ticket, the
same command can write the whole thing, so it never exists with placeholders:

```bash
pin todo --ticket "Fix the silent hangar sweep" pri:1 \
  --problem "The sweep exits 0 while every drop errors: safe_rm is not imported." \
  --approach "Import it, and propagate the wrapper's exit status." \
  --acceptance "a sweep with a failing drop exits non-zero" \
  --acceptance "the alert fires within one sweep"

pin todo --ticket "Fix the silent hangar sweep" --body-file ticket.md   # or --body-file - (stdin)
```

`--problem`, `--approach` and `--acceptance` (repeatable) each imply `--ticket`, and
`--flag=value` works too. A `--body-file` is markdown below the title: prose before the
first `##` heading becomes the description, `## Problem` and `## Approach` fill those
sections, and `## Acceptance` list items (`- `, `- [ ] `, `- [x] `) become criteria.
`--body-file` without `--ticket` adds plain prose and no scaffold. The file is read before
anything is allocated, so a bad body creates no task: a `# ` title line, `## Notes` or
`## Log` (append-only journals pin writes itself), a repeated or empty section, a nested
list item, or a non-list line under `## Acceptance` are refused, and `## problem` in any
case fills `## Problem`. A `#` or `##` line counts as a heading even inside a code fence,
because pin's section reader does not track fences; indent it in a code sample. Each
criterion is one line. The file or stdin is read before the project lock is taken, so a
slow pipe never blocks other `pin` commands. It is the safe channel for long prose:
quotes, `$` and backticks arrive verbatim.

### Section prose (Problem, Approach, custom)

Fill a `--ticket` scaffold's free-prose sections without opening an editor — so an
agent can author a whole ticket over the CLI, never hand-editing the file:

```bash
pin problem 1 "EM is rarely run; always-on monolith, intermittent use."   # set ## Problem
pin approach 1 "Keep EM as the brain; move interception to mitmproxy."     # set ## Approach
pin section set 1 "Risks" "Second CA to manage; pinned apps fail."         # any custom section
pin section add 1 Problem "Evidence: ~3,300 LOC Rust, two launchd agents." # append a paragraph
pin problem 1 --file problem.md                                             # text from a file
pin approach 1 --file -                                                     # or from stdin
```

`problem` and `approach` are shortcuts for `section set`; every section command takes
`--file PATH` (or `--file -`) in place of the text argument. Text holding a `#` or `##`
heading line is refused, since it would split the section. Setting or appending to a
section that still holds the scaffold placeholder replaces the placeholder, and so does
the first `pin acceptance add` on a fresh ticket. A missing section is created
above `## Acceptance`/`## Notes`/`## Log`, keeping the description together. The managed
sections `Acceptance`, `Notes`, and `Log` are rejected — use `pin acceptance` and `pin note`.

### Dependencies and planning

```bash
pin "Deploy" depends:1,2 pri:1         # create task with dependencies
pin deps 5                              # forward deps + reverse lookup
pin ls --ready                          # only tasks whose deps are all DONE
pin ls --ready --json | jq '.[0].id'   # pick next actionable task
```

### Suggested task template

```markdown
---
state: todo
pri: 2
by: 2026-02-01
tags: [ai, assistant]
depends_on: [3, 4]
meta:
  source: standup-2026-02-27
  from: alice
  to: bob
---

# <short, testable outcome>

## Goal
<one sentence>

## Acceptance
- [ ] <verifiable result>
- [ ] <test or command to run>

## Context
- Files: <paths>
- Links: <issues/docs>

## Notes for assistant
- Constraints: <style/tech>
- Assumptions: <if any>
```

### Workflow tips

- Keep tasks small and specific — one outcome per ticket.
- Include concrete acceptance checks; use `pin check` to toggle them as you go.
- Use `pin meta` to capture provenance: source meeting, who assigned it, and to whom.
- Use `depends:`, priorities and due dates, and let `pin next` pick: it returns one ready ticket and the reason (`pin next --begin` also claims it).
- Treat `pin note` as a running log — decisions, commands run, blockers hit.
- See `AGENTS.md` for machine-facing guidance and `docs/assistant-brief.md` for an extended agent workflow guide.

---

## MCP server — structured AI access

The punchlist MCP server gives AI assistants (Claude Desktop, Claude Code, Cursor, or any MCP-compatible client) direct, structured access to your tasks. Instead of grepping markdown files and burning tokens on raw text, the AI navigates typed data: domains, configs, filtered queries, metadata-only listings.

The MCP server is a standalone Python process that reads and writes the same files `pin` does. They coexist — use `pin` from the terminal, use MCP from your AI tools, edit tasks in Obsidian or nvim. The filesystem is the shared contract.

### Why use it?

| Without MCP | With MCP |
|---|---|
| AI greps 600 task files to find blocked items | `punchlist_list(state="BLOCK")` — metadata only, ~500 tokens |
| AI guesses at file naming and config format | `punchlist_create(title="...")` — correct by construction |
| AI reads entire task bodies to answer summary questions | `punchlist_summary` — counts by state, priority, tags |
| Context window fills with raw markdown | Metadata-first: bodies only on explicit `punchlist_get` |

### Setup

```bash
cd mcp/
python3 -m venv .venv
source .venv/bin/activate
pip install -e .
```

### Configure for Claude Code

Add to your project's `.mcp.json` or `~/.claude.json`:

```json
{
  "mcpServers": {
    "punchlist": {
      "command": "/path/to/punchlist/mcp/.venv/bin/python3",
      "args": ["/path/to/punchlist/mcp/server.py", "--root", "/path/to/workspace"]
    }
  }
}
```

### Configure for Claude Desktop

Same JSON format, placed in:
- macOS: `~/Library/Application Support/Claude/claude_desktop_config.json`
- Linux: `~/.config/Claude/claude_desktop_config.json`

### Available tools

| Tool | Purpose | Token cost |
|---|---|---|
| `punchlist_discover` | List all domains, states, task counts | Very low |
| `punchlist_list` | Filtered metadata (no body) — state, tag, priority, search, date | Low |
| `punchlist_get` | Full task with body, notes, log | Medium |
| `punchlist_search` | Full-text across titles and bodies | Medium |
| `punchlist_create` | Create task — auto-ID, correct filename, config update | Low |
| `punchlist_update` | Change state/priority/tags, add notes — auto-logged | Low |
| `punchlist_summary` | Dashboard: counts by state, priority, top tags | Medium |
| `punchlist_cross_domain` | Query across all domains at once | Medium–High |

### Multi-domain workspaces

Point `--root` at a parent directory and the server discovers all nested punchlist domains automatically:

```
workspace/
  .punchlist/config.yaml    ← root config (shared defaults)
  home/
    .punchlist/config.yaml  ← domain: "home"
    tasks/
  work/
    .punchlist/config.yaml  ← domain: "work"
    quantum/
      .punchlist/config.yaml ← domain: "work/quantum" (nested)
      tasks/
```

Each domain has its own states, ID counter, and task set. The root config provides fallback defaults.

### Works alongside Obsidian

Task files are plain markdown with YAML frontmatter — Obsidian reads them natively. Point an Obsidian vault at your workspace, edit tasks in Obsidian's editor, and the MCP server sees changes immediately (no caching, no sync). The MCP server adds structured query and mutation that Obsidian doesn't have; Obsidian adds rich editing and linking that the MCP doesn't need.

### Typical AI workflow

```
1. punchlist_discover        → orient: what domains, what states
2. punchlist_summary         → lay of the land: counts, recent activity
3. punchlist_list(state=...) → filtered metadata
4. punchlist_get(id=...)     → drill into one task
5. punchlist_update(id=...)  → change state, add notes
```

For implementation details, see `mcp/PLAN.md` (architecture) and `mcp/SETUP.md` (setup guide).

---

## Sharing tickets with a repo

A ticket is a file, so it can travel with the code it describes: a contributor clones, runs `pin ls`, and a pull request carries the code change and the ticket change in one diff. Two things make that safe.

**Keys.** Sequential numbers collide when two clones cannot see each other, so every task also has a short random `key` that never changes. Use the number at your own desk and the key anywhere someone else will read it.

```bash
pin todo "Fix the parser"       # Created task 12: ...   Key: k7f3qa
pin show k7f3qa                 # the same task as pin show 12
pin note k7f3 "found the cause" # a unique prefix (4+ characters) works where only a reference can appear
pin done k7f3qa                 # state commands and pin tag need the full key
pin keys                        # is this scope minting keys?
pin keys on                     # turn it on for an existing scope
```

New scopes mint keys from the start. For an existing scope, run `pin keys on` once every machine that writes it has pin 1.4.0 or later: an older pin strips the key when it rewrites a task.

**Local numbers.** In a repo shared by git, even the number has to stop being shared: two clones would both mint the next one.

```bash
pin keys local     # new tasks are named <key>-<slug>.md and hold no number (pin share --init does this too)
pin todo "..."     # Key: k7f3qa ... Created task 12: tasks/k7f3qa-....md   (12 is yours alone)
pin show 12        # still works at your desk; another clone may call the same task 31
```

Each checkout keeps its own numbers in `.punchlist/local/index`, which git ignores. A number never changes and is never reused; a task that arrives by a pull takes the next one. Older `NNN-slug.md` tasks keep theirs. Dependencies on keyed tasks are stored by key. Anything that reads task files directly, not through `pin` or `--json`, will find no `id:` on the new files, so check your own scripts before switching a scope over.

**Existing tasks.** A scope's old tasks are known by number in commits, notes and memory. Migrating gives each a key without any number changing meaning.

```bash
pin keys --plan               # what would happen, one line per task; changes nothing
pin keys --apply --keys-only  # step one: every task gains key and legacy_id, file names unchanged
pin keys --apply              # the whole move: files renamed <key>-<slug>.md, dependencies stored by key
```

Each task keeps its number as `legacy_id`, which is committed, so every checkout numbers it the same: `pin show 93` answers here, in a clone that pulls the migration, and in a fresh clone. Keys for old tasks are derived from the task, not drawn, and the migration writes nothing that depends on who ran it or when. Two checkouts that migrate the same scope apart therefore produce the same files and merge cleanly. `--apply` can be run again at any time: a second run changes nothing, an interrupted one is finished, and a task created the old way since then is picked up.

`--keys-only` exists for version skew. A pin older than 1.4.0 lists a scope after that step as before, but shows a renamed task as number 0 and drops fields it does not know when it rewrites a file. Do the full move once every host that writes the scope runs 1.4.0 or later. `pin keys --apply` refuses a scope with duplicate or mismatched numbers, or frontmatter it cannot rewrite faithfully, and names the repair. `pin doctor` reports `duplicate_legacy_id` when two tasks claim one old number (the older task keeps it), and `pin renumber --collisions` settles it. If git puts the files back as they were, nothing is lost: the numbers still answer, and `pin keys --apply` gives the same result again.

**Private tickets.** Location decides what travels. `tasks/` is tracked by git; `tasks/private/` is ignored.

```bash
pin share --init --dry-run   # see the plan
pin share --init             # every existing ticket moves to tasks/private; nothing is shared yet
pin share 12                 # move a ticket into tasks/, where git will pick it up
pin private 12               # move it back
pin todo --private "..."     # or --shared, to override the scope's default (private)
pin ls --shared              # what travels;  pin ls --private  for what stays
pin share 12 --dry-run       # print the whole text that would leave, flagged lines marked
pin hooks install            # commit and merge guard: refuses a private ticket or a credential
pin doctor --staged          # the same check, for CI
```

If you make a ticket private on one branch and then check out another that still carries it, git puts the tracked copy back beside your private one. pin keeps working: it treats the two files as the one ticket they are (same key, whatever the file names), uses the private copy, lists the ticket once, and says so on stderr. `pin doctor` reports `shared_and_private` with the way out: `git rm` the tracked copy on that branch too, or delete the private copy to keep it shared there. Until then the tracked copy is left exactly as git has it, so a teammate's later changes to it do not show in your lists.

A shared ticket cannot depend on a private one. `pin share` moves the whole file, notes and log included, so read a ticket before you commit it. Sharing cannot be undone once pushed: `pin private` stops future changes leaving, but the history and every clone keep what was committed. The hook guards against accidents (it is per clone, and `--no-verify` skips it), and pin itself never stages, commits or pushes.

**Who is on it.** A ticket carries its assignee, and taking a ticket is what claims it.

```bash
pin begun 12                 # the ticket is now yours: assignee is set to you, and logged
pin assign 12 15 19 alice    # or say who, for several at once;  --me,  --clear
pin ls --mine                # what you hold, on any of your machines
pin ls --assignee alice      # what alice holds;  --unassigned  for what nobody does
```

A claim is advisory. pin never refuses one and locks nothing: it records the claim, and says so when it takes a ticket over from someone else. What makes a claim worth something is landing it early, where others will see it: push it to the default branch, or open a draft pull request. If two people claim the same ticket on different branches, the merge keeps the later claim, writes the other into the log, and `pin doctor` lists the ticket (`merge_claim_clash`) until `pin resolve --confirm ID`.

The assignee is recorded as you appear on log lines (`you@host`). Set `PIN_ACTOR` to choose the name, which also keeps a hostname out of a shared ticket.

**Two people, one ticket.** Every change to a ticket adds a log line and moves `updated_at`, so plain git conflicts whenever two branches touch the same ticket. pin merges a ticket by its parts instead:

| Part | How it merges |
|---|---|
| Log, notes | every entry from both sides, in time order |
| Acceptance items | matched by text; a tick from either side stands; new items from both are kept |
| Tags, dependencies, refs | as sets: one side's add and the other's remove both stand |
| State, priority, due, title | a change on one side stands; if both changed it, the side that acted later wins, and the overruled value is written into the log with who set it |
| Prose sections | line by line; conflict markers are left only where both sides rewrote the same lines |

```bash
pin hooks install     # also sets this up as a git merge driver, for this clone only
pin resolve           # no driver? rebuild every conflicted ticket from the three versions git kept
pin resolve --confirm 12   # acknowledge a merge that overruled or kept a DONE state
```

With the driver, most ticket merges never stop. Without it (a fresh clone, a CI runner), git leaves conflict markers and `pin resolve` gives the same file the driver would have: it reads the three versions from git's index, not the markers. It writes the working file and stops; you read it and `git add` it. If you have already edited the conflicted file by hand, `pin resolve` leaves it alone unless you pass `--force`.

If the folder is synced by Syncthing and two machines wrote one ticket at once, `pin resolve --sync` merges the `.sync-conflict-` copy back into the ticket and moves the copy to `.punchlist/local/conflicts/`. It needs no git.

**At the forge.** GitHub and GitLab merge on their own servers, where no clone's merge driver runs: there a ticket is plain text, and because every change moves `updated_at`, a pull request whose branch touched a ticket that has since changed on the default branch is reported as conflicting. (A tracked `.gitattributes` does not change this; GitHub ignores even git's built-in `union` driver.) The way through is one merge on your machine:

```bash
git fetch
pin mergeable            # the tickets this branch and the default branch both changed; exits 1 if any
git merge origin/main    # the driver settles them
git push                 # the pull request is mergeable again
```

With the hooks installed, pushing a branch prints the same list as a warning whenever there is one, and goes ahead; the hook never stops a push. A ticket that one side removed, renamed or made private while the other edited it is listed and marked: the driver cannot settle that, `git merge` stops on it, and you choose which side stands. The comparison is with `origin`'s default branch as of your last fetch.

Three things it holds to. A part of a ticket that neither side changed, or only one side changed, is carried over exactly; only a part both sides changed is merged by its structure. The result is the same whichever side does the merge. And a file under `tasks/` that is not a well-formed ticket (a README, frontmatter that is not valid YAML, CRLF line ends) is left to git's own merge. The driver and its routing live in the clone's own git settings (`.git/config`, `.git/info/attributes`); nothing tracked is written. One limit comes from git: it does not pass `-X ours` or `-X theirs` to a merge driver, so those options have no effect on tickets.

`pin doctor` reports `merge_conflict_markers` for a ticket a merge left for a person, and `merge_state_clash` when a merge settled two different states and one of them was DONE, until someone confirms it.

**Commits and tickets.** A number in a commit message means nothing to the next person once numbers are local, so commits name tickets by key, in a trailer:

```text
Stream the importer instead of loading it

Pin: k7f3qa            this commit is work on that ticket
Closes-Pin: k7f3qa     and it finishes it
```

```bash
git commit -m "Stream the importer" -m "Closes-Pin: 12"   # with the hooks installed, recorded as Closes-Pin: k7f3qa
pin log 12             # the commits that cite the ticket, newest first; --all for every branch
pin close-merged       # by hand: close what the last commits on the default branch finish
```

After a pull, `pin events --rev ORIG_HEAD` lists what it brought: tickets created, finished, handed to you, or unblocked.

With `pin hooks install`, a number in either trailer is rewritten to the ticket's key before the commit is recorded, and a number that names no ticket stops the commit. When a commit with `Closes-Pin` arrives on the default branch (a merge, a pull, a fast-forward, a commit made there), the ticket moves to DONE with the commit in its log. On any other branch nothing happens: a branch is a proposal. The ticket change is left in your working tree to commit. A ticket you reopen is not closed again by the same commit.

**Triage.** In a shared repo a ticket from an outside contributor lands in the backlog the moment their pull request merges, and nothing marks it as not yet looked at. A scope that triages names its maintainers; a ticket made by anyone else is born PROPOSED and waits.

```bash
pin triage on alice bob     # start triaging; alice and bob accept tickets (default: you)
pin triage                  # what is waiting, and who proposed it (--json)
pin triage accept 31        # accept: it moves to TODO and joins the backlog (pin todo 31 does too)
pin notdo 31                # decline
pin triage add carol        # also: rm NAME, off
pin propose "maybe a dark mode"   # anyone can propose by hand, in any scope
```

A PROPOSED ticket is not in `pin ls --ready` and `pin next` never picks it, whatever its priority. In a sharing scope triage is about what travels: a private ticket is born as asked, and `pin share` is what proposes it. A maintainer is an actor name as on a log line: a bare name matches that person on any host, `name@host` exactly. The setting lives in `.punchlist/collab.yaml`, so it travels with the repo.

Triage is advisory, like a claim, because pin cannot know who is typing. Anyone can move a PROPOSED ticket on; the log records who did, the command says so, and `pin doctor` lists an open ticket that no maintainer has accepted (`triage_bypassed`). Accepted means a maintainer created it, moved it into TODO or BEGUN, or ran `pin triage accept` on it; a maintainer's priority, note or assignment on a waiting ticket is not acceptance. An accepted ticket stays accepted while people work it, and stops being so when it is declined or proposed again. Tickets already in the scope when triage was switched on are not judged: in a git repo that is the tickets in the commit that turned it on, so a ticket written on a branch last week and merged today is judged as the new arrival it is. An agent (`agent:NAME`) is not the person NAME, and `pin triage on` run by an agent asks for the maintainers by name. PROPOSED is built in: a scope whose `config.yaml` lists its own states has it too, unless it already uses the name.

**Where a ticket came from.** A ticket found while working another records it: `pin todo "the importer drops empty rows" from:12`. The link is stored as the other ticket's key (`from: k7f3qa`), or its number where the scope has no keys, and is never changed. `pin show` prints `From:` on the ticket and `Spawned:` on the one it came from, `pin deps` lists both with titles, and `--json` carries `from` (and `spawned` on `pin show`). A `from:` that names no ticket is refused.

**Private notes on a shared ticket.** Sharing is all or nothing by location, so one sensitive detail would otherwise force a whole ticket private.

```bash
pin note --private 12 "the bucket is acme-staging-7 on the internal account"
pin show 12                    # private notes print in a section of their own
pin note ls --private 12       # numbered;  pin note rm --private 12 1  removes one
```

A private note is never written into the ticket. It goes to `tasks/private/notes/<key>.notes`, which git ignores and the commit guard refuses, and it is attached to the ticket by its key, so it stays with the ticket through `pin share`, `pin private`, a rename and a merge. Another clone sees the ticket without it. `pin ls` marks a ticket that has private notes, `--json` carries them as `private_notes` (and `has_private_notes` in a list), and `pin doctor` reports notes whose ticket is gone. It is for the detail that should not travel, an internal host or a customer's name; a credential still belongs in neither kind of note.

**Credentials.** A credential does not belong in a ticket, private or shared: write where it lives (the vault path, the secret's name), not the value. Because `pin share` moves a ticket's whole history, pin checks what the ticket holds before it leaves. `pin share` refuses a ticket that holds a private key, a cloud or service token (AWS, GitHub, GitLab, Slack, Stripe, Google, npm, Hugging Face, Telegram, `sk-` keys), a JSON web token, a bearer token, or a password or secret in a URL. It names the ticket, the line and the kind, and never prints the text. `pin doctor --staged` runs the same patterns over the ticket content a commit or merge would carry, read from the index, and `pin doctor` reports `credential_in_shared_ticket`. A title makes the file name, so a credential in a title is in the path as well: pin then leaves the slug out of what it prints, and the ticket needs a new title and file name before it can be shared.

The same check runs as you type. `pin todo`, `pin note`, `pin problem`, `pin approach`, `pin section`, `pin acceptance add` / `set` and `pin meta` scan the ticket as it is about to be written. On a ticket that travels with the repo the write is refused and the file is left as it was; on a private ticket, or in a scope that does not share, the text is written and a warning on stderr names the line and the kind. Only what the write adds counts, so a ticket that already holds a flagged line can still be worked on. `pin edit` cannot refuse what your editor saved, so it warns once the editor closes. A file name never holds what the scan flags: the slug is made from the title with the finding masked.

If a flagged line is not a credential, `pin share ID --allow-flagged` shares that one ticket (or, for a ticket already shared, records the decision in place). The override is written to the ticket's log with who made it, and it covers only the text that was looked at: a credential added later is flagged again.

The list is short and high-confidence on purpose. pin is not a general secret scanner; for wider coverage put one in `.git/hooks/pre-commit.local`, which the pin hook runs first (`pre-merge-commit.local` does the same for merges):

```bash
#!/bin/sh
exec gitleaks protect --staged --redact
```

Log lines record who made each change (`[by you@host]`). Set `PIN_ACTOR` to choose the name, for example to keep a hostname out of a public repo.

---

## Configuration

`.punchlist/config.yaml` supports:

- `states`: list of state definitions with `name`, `aliases`, and `tui_hotkey`
- `ls_state_order`: custom state ordering for `pin ls`
- `next_id`: next task id (auto-managed)
- `id_width`: zero padding width for filenames (default 3)
- `title_max_len`: max stored title length before truncation (default 80)
- `ls_title_max_len`: max title length shown in `pin ls` (default 80)
- `edit_start_insert`: add `+startinsert` for vim/nvim (default true)
- `edit_goyo`: add `+Goyo` for vim/nvim (default false)
- `browse_margin`: columns of left/right margin in `pin browse` (default 12)
- `accepting`: when false, the scope is closed to new tasks — `pin todo` walks up to the nearest accepting parent scope, while `ls`/`done`/`note` still serve the scope (default true)

`.punchlist/collab.yaml` holds the collaboration settings (`keys_since`, `sharing`, `default_visibility`, `min_pin`). It is written by `pin keys` and `pin share --init`; it is a file of its own because pins before 1.4.0 drop `config.yaml` fields they do not know.

```bash
pin config          # open config in $EDITOR
pin config migrate  # backfill new config fields without overwriting yours
```

State config rules: `name` and aliases must be single-word tokens; `tui_hotkey` must be a single character and cannot conflict with reserved keys (`n`, `q`, `j`, `k`, `J`, `K`, space, `e`, `0–9`).

---

## Data layout

```
your-project/
  .punchlist/
    config.yaml       # project config
    collab.yaml       # collaboration settings (only when keys or sharing are on)
    local/index       # this checkout's numbers for key-named tasks (never committed)
  tasks/
    001-write-outline.md
    002-review-plan.md
    private/          # sharing scopes: tickets git ignores
    ...
  .trash/             # deleted tasks land here (not permanently removed)
```

The punchlist source tree includes:

```
punchlist/
  cmd/                # Go CLI commands
  config/             # config loading and state catalog
  task/               # task parsing and serialization
  mcp/                # MCP server (Python, optional)
    server.py         # MCP server implementation
    pyproject.toml    # Python package config
    .venv/            # Python virtual environment (after setup)
  docs/               # extended documentation
  AGENTS.md           # machine-facing agent instructions
```

Tasks are plain markdown files with YAML frontmatter. Config is plain YAML. Nothing is hidden, encoded, or proprietary.

---

## Shell integration (optional)

Get notified when you `cd` into a punchlist-enabled folder:

```bash
# find nearest parent with .punchlist
_punchlist_root() {
  local d="$PWD"
  while [[ "$d" != "/" ]]; do
    [[ -d "$d/.punchlist" ]] && { print -r -- "$d"; return 0 }
    d="${d:h}"
  done
  return 1
}

_punchlist_task_count() {
  local root tasks_dir
  root="$(_punchlist_root)" || return 1
  if [[ -d "$root/tasks" ]]; then
    tasks_dir="$root/tasks"
  elif [[ -d "$root/.punchlist/tasks" ]]; then
    tasks_dir="$root/.punchlist/tasks"
  else
    return 1
  fi
  local -a files
  files=("$tasks_dir"/*.md(N))
  print -r -- "${#files[@]}"
}

typeset -g _PUNCHLIST_LAST_COUNT=""
_punchlist_maybe_notice() {
  [[ -o interactive ]] || return 0
  local count
  count="$(_punchlist_task_count)" || { _PUNCHLIST_LAST_COUNT=""; return 0 }
  if [[ "$count" != "$_PUNCHLIST_LAST_COUNT" ]]; then
    local plural=""
    (( count != 1 )) && plural="s"
    print -r -- "${count} task${plural}. Use \`pin ls\` to review."
    _PUNCHLIST_LAST_COUNT="$count"
  fi
}
```

---

## Development

```bash
make check    # go test ./... && go vet ./...
make build    # builds ./pin with version from VERSION file
make install  # go install with version ldflags
```

For command grammar details, see `docs/grammar.md`.

### End-to-end check of the collaboration features

`scripts/e2e_collab.py` plays several contributors (separate clones, actor names and git identities) against a real remote and checks what each of them ends up with: keys and local numbers, private tickets and notes, the merge driver and `pin resolve`, claims, `Closes-Pin`, the credential guard, triage, `pin events` and `pin next`, `pin set`, `pin retitle`, and the key migration.

```bash
scripts/e2e_collab.py                        # remote is a bare repository in a temp folder
scripts/e2e_collab.py --github you/pin-e2e   # remote is a private scratch repository on GitHub
scripts/e2e_collab.py --list                 # the scenarios;  --only NAME,  --keep,  -v,  --report FILE
```

With `--github` it also opens and merges pull requests (merge commit, squash, rebase, two pull requests on one ticket, an outsider's proposal). The scratch repository is created private if missing; an existing one is used only if its description carries the script's marker, because the script force pushes `main` there between scenarios. It needs `gh` logged in with the `repo` scope. Every contributor pushes as your one GitHub account, so it does not cover forks or review rules.

What the GitHub run established (2026-12-01): a `Closes-Pin` line survives merge, squash and rebase merges and closes the ticket on the next pull; and when two pull requests change one ticket, GitHub reports the second as conflicting, because the merge driver is a setting of each clone and the forge merges tickets as plain text. Merging `main` into the branch locally, where the driver runs, clears it. `pin mergeable` and the pre-push warning say so before the push.

### Releasing

A release is a push. Write the changes under a `## <version> (unreleased)` heading in
`CHANGELOG.md` as you go; when it is time:

```bash
scripts/bump.sh --dry-run   # what would change
scripts/bump.sh --commit    # the version the changelog marks (unreleased); or: patch, minor, major, X.Y.Z
git push origin main        # this is the release
```

`scripts/bump.sh` checks that the version is higher than the current one, that its tag does not
exist, and that the changelog section has notes; runs the tests, vet and `scripts/e2e_collab.py`;
then writes `VERSION` and takes the `(unreleased)` mark off the heading. It never pushes or tags.
By hand, the same thing is: bump `VERSION`, make the heading exactly `## <version>`, commit.

Every update bumps the version, at least the patch number:

| Change | Bump | Example |
|---|---|---|
| any update: a fix, a small feature, docs that ship in the binary | patch | 1.3.9 to 1.3.10 |
| a significant feature | minor | 1.3.10 to 1.4.0 |
| a major overhaul, or anything that breaks how existing task files or commands work | major | 1.4.0 to 2.0.0 |

Numbers are not padded: 1.3.10 follows 1.3.9. When a push to main changes `VERSION`, the `auto-release`
workflow runs the tests and the end-to-end check, tags `v<version>`, publishes the GitHub release with that
changelog section as its notes, attaches binaries for Linux, macOS and Windows, and
bumps the Homebrew tap. Users then get it with `brew update && brew upgrade punchlist`.

Pushes that leave `VERSION` alone never release. A version whose tag already exists is
skipped, and one without a changelog section fails before anything is tagged. To release
the current `VERSION` by hand, run the workflow from the Actions tab
(`gh workflow run auto-release`).

The tap bump needs a repository secret, `HOMEBREW_TAP_TOKEN`: a fine-grained token with
Contents read and write on `GiantRavens/homebrew-tap`. Without it the run fails at the
tap step with that message, after the release exists; add the secret and rerun the job.
`scripts/release.sh --manual` does the same from your machine when Actions is unavailable.

---

## Project

Punchlist is open source software.

- Author: Skip Levens
- Organization: Giant Ravens
- License: MIT
- Project home: https://github.com/GiantRavens/punchlist
