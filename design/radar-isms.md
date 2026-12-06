# What a pin is, and the Radar ideas it adopts

Status: draft 2026-12-05. All six parts and the default states are built on branch `radar-isms`. What remains is listed under each part and in Open questions.

## What a pin is

**A pin is a piece of work that someone here will do.** It has one owner, it can be finished, and
finishing it changes something.

A pin is not:

- **A record of what someone else said they would do.** That belongs in the record of the meeting
  where it was said. On 2026-12-05 one scope held 3,357 pins of this kind, and none were the
  owner's work.
- **A note, a reminder to read something, or a place to keep a link.** Those belong in notes.
- **A relationship.** "Waiting on Marc" describes why a pin is stuck. It is a fact about a pin and
  never a pin or a state of its own.

The test for a new field or state is the same: does it describe the work, its owner, or its end?
If it describes something else, it does not belong in pin.

## Why Radar

Apple's Radar kept a small set of ideas apart that most trackers blur. Each idea below answers one
question, and is one line of YAML.

| Question | Radar's idea | In a pin |
|---|---|---|
| How much does it matter? | Priority, P1 to P4 | `priority: 1` |
| Has anyone decided that? | Screened or unscreened | no `priority:` means unscreened |
| Where is it in its life? | Analyze, Integrate, Build, Verify, Close | `state:` |
| How did it end? | Resolution | `resolution: changed` |
| What is it a copy of? | Duplicate of an original | `duplicate_of: k7m2qa` |
| By when, or for what? | Milestone | `milestone: 1.5.0` |
| Who asked for it? | Originator | `originator: skip@mjolnir` |
| Who checks it? | Verify goes back to the originator | state VERIFY |
| Whose area is it? | Component | `component: forge/kernel` |

## 1. Priority (built)

Four ranks, with the meanings Radar gave them:

| Rank | Meaning |
|---|---|
| P1 | show stopper |
| P2 | expected |
| P3 | important |
| P4 | nice to have |

The file does not change: `priority: 1` is P1. `pin` reads `p1`, `P1` or `1`, and prints `P1`.
A pin with no priority is **unscreened**: nobody has decided how much it matters.
`pin ls --unscreened` lists them. The count of unscreened pins is the first number a person or an
agent doing triage should drive to zero.

Values 5 to 10 remain valid, because files that hold them exist. They have no name.

## 2. Resolution (built)

A closed pin says how it ended. One word, set when the pin is closed:

| Kind | Resolution | Meaning |
|---|---|---|
| Done | `changed` | the work was done and something is different |
| Done | `already-satisfied` | other work had already done it |
| Not done | `duplicate` | another pin covers it (`duplicate_of:` names it) |
| Not done | `not-to-be-fixed` | a decision not to do it |
| Not done | `behaves-correctly` | there was no problem |
| Not done | `cannot-reproduce` | the problem could not be found |
| Not done | `insufficient-information` | nobody could say what was wanted |
| Not done | `third-party` | it is someone else's to do |
| Not done | `aged-out` | closed by a rule because nobody touched it |

`pin done 12` records `changed`. `pin done 12 as:already-satisfied` and
`pin notdo 12 as:aged-out` record the others. `pin notdo` with no reason is refused, because "not done, no reason" is the closure nobody can
audit later. That is the default, as it was in Radar. A scope turns it off in its own
`.punchlist/config.yaml` with `require_resolution: false`. `pin set --state notdo --as REASON`
holds to the same rule.
Reopening a pin clears its resolution. In a merge, the resolution travels with the state that stands.

Why it is next: a rule that closes old pins is only safe if each closure says so.

## 3. Duplicates (built)

`pin dupe 14 of 9` closes 14 with `resolution: duplicate` and `duplicate_of:` set to 9's key.
`pin show 9` lists its duplicates and their count. A high count is evidence the pin matters.
A chain is followed to the real original. A pin with duplicates of its own cannot be made a
duplicate until they are pointed elsewhere. Not built: telling the duplicates when the original closes.

## 4. Milestone (built)

`milestone:` is a short name: a version, a date or an event. `pin ls --milestone 1.5.0` filters, and
`pin milestones` shows each one with its open, closed and unscreened counts. A milestone is a
target shared by many pins. It is never a state.

## 5. Originator and VERIFY (built)

`originator:` is who filed the pin, set once at creation. It differs from `assignee:`, who does it.

VERIFY is a state between BEGUN and DONE. `pin fixed 12` moves a pin there. The originator, or
anyone but the worker, then runs `pin verified 12` to close it or `pin reopen 12 "why"` to send it
back. The commands are past tense on purpose: each reports what the person did. The worker may
still run `pin done`, and the log then records that the pin was closed without being verified. The one
who did the work is not the one who closes it. This matters most when an agent does the work.

VERIFY is off unless a scope turns it on. A person working alone closes their own pins.

Radar's weakness here was that nobody counted the Verify queue. `pin ls --to-verify` lists what
waits for the person asking. Not built: the count in a summary.

## 6. Component (built)

`component:` is a path such as `forge/kernel`. A scope's config may name an owner for a component,
and a new pin filed there starts assigned to that owner.

## Default states (built, except VERIFY)

The states pin ships with become:

```
PROPOSED  TODO  BEGUN  BLOCKED  (VERIFY)  DONE  NOTDO  DEFER
```

FOLLOWUP, CONFIRM and REVIEW leave the defaults. They were three meanings under one state:
waiting on someone (BLOCKED, with who), checking a fix (VERIFY), and someone else's commitment
(not a pin). A scope that wants a FOLLOWUP state adds it to its own `config.yaml`, as it can add
any state, and pin treats it like any other custom state.

Existing scopes keep working. `pin init` has always written the state list into a scope's
`config.yaml`, so every scope made before this change names FOLLOWUP and keeps it. A scope that
does not list it and has pins in FOLLOWUP is reported by `pin doctor`, with the commands to move
them. `pin followup` in a scope without the state changes nothing and prints the lines to add.

## What is not adopted

- **CC lists and notifications.** A pin is a file. Who watches it is git's business.
- **Target build.** `milestone:` covers it at this size.
- **Screening by someone who does not own the work.** Radar's own engineers named this as its main
  failure: mass low priorities set by people who could not judge. An agent may propose a priority;
  the owner of the component sets it.
- **Mass closing with no trace.** Every rule-driven closure carries `aged-out`.

## Open questions

1. Settled 2026-12-05: `pin notdo` needs a reason by default, and a scope's config can turn that off.
   `pin browse` asks too, and so does a scope's own closed state: a state entry can carry `role:` and
   `resolution:`, and DUPLICATE, WONTFIX, CANCELLED and CANCELED are read by name.
2. Settled in the build: the state is VERIFY; the commands are `fixed`, `verified` and `reopen`.
3. Should P5 to P10 be retired in a later version, with `pin doctor` naming the pins that use them?
