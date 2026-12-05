#!/usr/bin/env python3
"""End-to-end check of pin's collaboration features against a real git remote.

Several contributors (separate clones, separate actor names, separate git
identities) work one shared scope through a remote. By default the remote is
a bare repository in a temp folder. With --github OWNER/REPO it is a private
scratch repository on GitHub, and a further set of scenarios runs that only a
forge can answer: what the merge button does with a ticket two pull requests
both changed, and whether a Closes-Pin trailer survives a squash or a rebase.

    scripts/e2e_collab.py                         # local bare remote
    scripts/e2e_collab.py --github me/pin-e2e     # also the pull request scenarios
    scripts/e2e_collab.py --only triage --keep    # one scenario, keep the clones

The scratch repository is created private if it does not exist. One that does
exist is used only if its description is the marker below: the script force
pushes main and deletes branches there between scenarios, so it must never be
pointed at a repository that holds anything.

Every fixture is synthetic. Standard library only.
"""

import argparse
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path

MARKER = "pin e2e scratch: reset by scripts/e2e_collab.py, safe to delete"

# assembled at run time so no scanner mistakes this file for a leak
FAKE_GITHUB_TOKEN = "ghp_" + "A1b2C3d4E5f6" * 3
FAKE_AWS_KEY = "AKIA" + "QWERTYUIOPASDFGH"


class Failed(Exception):
    pass


class Result:
    def __init__(self, name):
        self.name = name
        self.checks = []  # (ok, text)
        self.findings = []  # things worth knowing that are not pass or fail
        self.error = None
        self.seconds = 0.0

    @property
    def ok(self):
        return self.error is None and all(ok for ok, _ in self.checks)


class Contributor:
    def __init__(self, world, name, path):
        self.world = world
        self.name = name
        self.path = Path(path)

    def env(self, actor=None):
        e = dict(os.environ)
        e.update(
            PATH=str(Path(self.world.pin_bin).parent) + os.pathsep + e.get("PATH", ""),
            PIN_ACTOR=actor or self.name,
            GIT_CONFIG_GLOBAL=os.devnull,
            GIT_CONFIG_NOSYSTEM="1",
            GIT_TERMINAL_PROMPT="0",
            GIT_MERGE_AUTOEDIT="no",
            GIT_AUTHOR_NAME=self.name.title(),
            GIT_AUTHOR_EMAIL=f"{self.name}@example.invalid",
            GIT_COMMITTER_NAME=self.name.title(),
            GIT_COMMITTER_EMAIL=f"{self.name}@example.invalid",
        )
        e.pop("PUNCHLIST_ROOT", None)
        return e

    def run(self, argv, ok=True, actor=None, stdin=None):
        """Run a command in this clone. ok=True: must exit 0. ok=False: must
        not. ok=None: either. Returns (exit code, stdout, stderr)."""
        p = subprocess.run(argv, cwd=self.path, env=self.env(actor), input=stdin,
                           capture_output=True, text=True, timeout=180)
        self.world.trace(self.name, argv, p)
        if ok is True and p.returncode != 0:
            raise Failed(f"{self.name}: `{' '.join(argv)}` exited {p.returncode}\n{p.stdout}{p.stderr}")
        if ok is False and p.returncode == 0:
            raise Failed(f"{self.name}: `{' '.join(argv)}` was expected to fail and did not\n{p.stdout}{p.stderr}")
        return p.returncode, p.stdout, p.stderr

    def pin(self, *args, **kw):
        return self.run([self.world.pin_bin, *args], **kw)

    def git(self, *args, **kw):
        return self.run(["git", *args], **kw)

    def out(self, *args, **kw):
        return self.pin(*args, **kw)[1]

    def json(self, *args, **kw):
        text = self.out(*args, "--json", **kw)
        try:
            return json.loads(text)
        except json.JSONDecodeError as exc:
            raise Failed(f"{self.name}: `pin {' '.join(args)} --json` did not print JSON: {exc}\n{text}")

    def new(self, title, *mods, shared=True, actor=None):
        """Create a ticket; return its key."""
        args = ["todo"] + (["--shared"] if shared else ["--private"]) + [title, *mods]
        text = self.out(*args, actor=actor)
        for line in text.splitlines():
            if line.startswith("Key: "):
                return line.split()[1]
        raise Failed(f"{self.name}: no key in the output of pin todo\n{text}")

    def show(self, ref):
        return self.json("show", ref)

    def tickets(self, *flags):
        return self.json("ls", *flags)

    def keys(self, *flags):
        return sorted(t["key"] for t in self.tickets(*flags))

    def commit(self, msg, *more):
        self.git("add", "-A")
        args = ["commit", "-q", "-m", msg]
        for m in more:
            args += ["-m", m]
        self.git(*args)

    def push(self, ref="HEAD", ok=True):
        return self.git("push", "-q", "origin", ref, ok=ok)

    def pull(self, ok=True):
        return self.git("pull", "-q", "--no-rebase", "origin", "main", ok=ok)

    def sync(self, msg):
        """Commit, take what the others pushed, push."""
        self.commit(msg)
        self.pull()
        self.push()

    def file_of(self, key):
        return Path(self.show(key)["path"])

    def codes(self):
        """pin doctor's findings; each names its check, file and severity."""
        _, text, _ = self.pin("doctor", "--json", ok=None)
        found = json.loads(text).get("findings") or []
        return found


class World:
    def __init__(self, pin_bin, base, github=None, verbose=False):
        self.pin_bin = pin_bin
        self.base = Path(base)
        self.github = github
        self.verbose = verbose
        self.log = []
        self.n = 0
        self.dir = None
        self.remote = None

    def trace(self, who, argv, p):
        line = f"[{who}] $ {' '.join(argv)}  -> {p.returncode}"
        self.log.append(line)
        tail = (p.stdout + p.stderr).strip()
        if tail:
            self.log.append("    " + tail.replace("\n", "\n    ")[:1500])
        if self.verbose:
            print(self.log[-2] if tail else self.log[-1])
            if tail:
                print(self.log[-1])

    def fresh(self, name, seed=None):
        """A new remote for one scenario, holding a sharing scope on main."""
        self.n += 1
        self.dir = self.base / f"{self.n:02d}-{name}"
        self.dir.mkdir(parents=True)
        seeder = Contributor(self, "seed", self.dir / "seed")
        seeder.path.mkdir()
        boot = Contributor(self, "seed", self.dir)
        if self.github:
            self.remote = f"git@github.com:{self.github}.git"
        else:
            self.remote = str(self.dir / "remote.git")
            boot.git("init", "-q", "--bare", "--initial-branch=main", self.remote)
        seeder.git("init", "-q", "--initial-branch=main")
        seeder.git("remote", "add", "origin", self.remote)
        (seeder.path / "README.md").write_text("# scratch\n\nA synthetic repository for pin's end-to-end check.\n")
        if seed:
            seed(seeder)
        else:
            seeder.pin("init")
            seeder.pin("share", "--init")
        seeder.git("add", "-A")
        seeder.git("commit", "-q", "-m", f"seed for scenario {name}")
        if self.github:
            self.reset_github(seeder)
        else:
            seeder.git("push", "-q", "origin", "main")

    def reset_github(self, seeder):
        seeder.git("push", "-q", "--force", "origin", "main")
        _, text, _ = seeder.git("ls-remote", "--heads", "origin")
        stale = [l.split("refs/heads/")[1] for l in text.splitlines() if not l.endswith("refs/heads/main")]
        if stale:
            seeder.git("push", "-q", "origin", "--delete", *stale)

    def clone(self, name, hooks=True):
        boot = Contributor(self, name, self.dir)
        boot.git("clone", "-q", self.remote, str(self.dir / name))
        c = Contributor(self, name, self.dir / name)
        if hooks:
            c.pin("hooks", "install")
        return c

    def gh(self, *args, ok=True):
        p = subprocess.run(["gh", *args], capture_output=True, text=True, timeout=180)
        self.trace("gh", ["gh", *args], p)
        if ok and p.returncode != 0:
            raise Failed(f"gh {' '.join(args)} exited {p.returncode}\n{p.stdout}{p.stderr}")
        return p.returncode, p.stdout, p.stderr


SCENARIOS = []


def scenario(name, github=False):
    def wrap(fn):
        SCENARIOS.append((name, github, fn))
        return fn
    return wrap


# ---------------------------------------------------------------- transport-agnostic

@scenario("numbers-do-not-collide")
def numbers(w, r, check):
    """Two clones each make their first ticket without seeing the other."""
    w.fresh("numbers")
    alice, bob = w.clone("alice"), w.clone("bob")
    ka = alice.new("Alice's first ticket")
    kb = bob.new("Bob's first ticket")
    check(alice.show(ka)["id"] == bob.show(kb)["id"], "each clone gave its own first ticket the same local number")
    alice.commit("alice: a ticket")
    alice.push()
    bob.sync("bob: a ticket")
    alice.pull()
    check(alice.keys("--shared") == bob.keys("--shared") == sorted([ka, kb]), "both clones hold both tickets, by the same keys")
    check(alice.show(kb)["title"] == "Bob's first ticket", "alice reads bob's ticket by its key")
    check(alice.show(ka)["id"] != alice.show(kb)["id"], "the arriving ticket took a different local number")
    check(not alice.codes() and not bob.codes(), "pin doctor is clean in both clones")


@scenario("private-stays-home")
def private(w, r, check):
    """A private ticket and a private note never reach the remote."""
    w.fresh("private")
    alice, bob = w.clone("alice"), w.clone("bob")
    shared = bob.new("Shared work")
    secret = bob.new("Bob's private plan", shared=False)
    bob.pin("note", "--private", shared, "the staging bucket is internal-7")
    bob.sync("bob: shared work")
    alice.pull()
    check(alice.keys() == [shared], "alice sees the shared ticket and nothing else")
    _, tree, _ = alice.git("ls-tree", "-r", "--name-only", "origin/main")
    check("tasks/private" not in tree, "nothing under tasks/private is in the remote's tree")
    check("private_notes" not in alice.show(shared) and "internal-7" not in json.dumps(alice.show(shared)),
          "the private note did not travel")
    check(len(bob.show(shared).get("private_notes") or []) == 1, "bob still has his private note")
    # forcing it past .gitignore is what the commit guard is for
    rel = bob.file_of(secret).relative_to(bob.path)
    bob.git("add", "-f", str(rel))
    code, out, err = bob.git("commit", "-q", "-m", "oops", ok=None)
    check(code != 0, "the commit guard refuses a private ticket added with git add -f")
    bob.git("reset", "-q")
    # moving it: share then private again
    bob.pin("share", secret)
    check(secret in bob.keys("--shared"), "pin share moves the ticket into what travels")
    bob.pin("private", secret)
    check(secret not in bob.keys("--shared"), "pin private moves it back")


@scenario("merge-driver")
def driver(w, r, check):
    """Two people change one ticket apart; the pull merges it by its parts."""
    w.fresh("driver")
    alice = w.clone("alice")
    k = alice.new("One ticket, two editors", "pri:3")
    alice.pin("acceptance", "add", k, "first criterion")
    alice.pin("acceptance", "add", k, "second criterion")
    alice.commit("the ticket")
    alice.push()
    bob = w.clone("bob")
    alice.pin("note", k, "alice was here")
    alice.pin("tag", k, "backend")
    alice.pin("check", k, "1")
    alice.commit("alice edits")
    alice.push()
    bob.pin("note", k, "bob was here")
    bob.pin("pri", k, "1")
    bob.pin("check", k, "2")
    bob.commit("bob edits")
    code, out, err = bob.pull(ok=None)
    check(code == 0, "the pull merged without stopping" + ("" if code == 0 else f": {out}{err}"))
    t = bob.show(k)
    body = t.get("body", "")
    check("alice was here" in body and "bob was here" in body, "both notes are in the ticket")
    check(t.get("priority") == 1, "bob's priority stands")
    check("backend" in (t.get("tags") or []), "alice's tag stands")
    check(body.count("- [x]") == 2, "both ticks stand")
    check("<<<<<<<" not in body, "no conflict markers")
    bob.push()
    alice.pull()
    check(alice.file_of(k).read_text() == bob.file_of(k).read_text(), "both clones end with the same file")
    check(not bob.codes(), "pin doctor is clean")


@scenario("no-driver-resolve")
def resolve(w, r, check):
    """A clone without the hooks gets a conflict; pin resolve rebuilds the ticket."""
    w.fresh("resolve")
    alice = w.clone("alice")
    k = alice.new("Edited from a bare clone")
    alice.commit("the ticket")
    alice.push()
    carol = w.clone("carol", hooks=False)
    alice.pin("note", k, "alice was here")
    alice.commit("alice edits")
    alice.push()
    carol.pin("note", k, "carol was here")
    carol.commit("carol edits")
    code, _, _ = carol.pull(ok=None)
    check(code != 0, "without the driver, git stops on the ticket")
    carol.pin("resolve")
    text = carol.file_of(k).read_text()
    check("alice was here" in text and "carol was here" in text and "<<<<<<<" not in text,
          "pin resolve rebuilt the ticket with both notes and no markers")
    carol.git("add", "-A")
    carol.git("commit", "-q", "-m", "merge")
    carol.push()
    alice.pull()
    check(alice.file_of(k).read_text() == text, "alice ends with the same file")


@scenario("claim-clash")
def claims(w, r, check):
    """Two people take one ticket on different branches."""
    w.fresh("claims")
    alice = w.clone("alice")
    k = alice.new("Wanted by two")
    alice.commit("the ticket")
    alice.push()
    bob = w.clone("bob")
    alice.pin("begun", k)
    alice.commit("alice takes it")
    alice.push()
    time.sleep(1.1)
    bob.pin("begun", k)
    bob.commit("bob takes it")
    code, out, err = bob.pull(ok=None)
    check(code == 0, "the pull merged" + ("" if code == 0 else f": {out}{err}"))
    t = bob.show(k)
    check(str(t.get("assignee", "")).startswith("bob"), f"the later claim (bob) holds the ticket, got {t.get('assignee')!r}")
    check("alice" in t.get("body", ""), "alice's claim is in the log")
    codes = [f.get("check") for f in bob.codes()]
    check("merge_claim_clash" in codes, f"pin doctor reports merge_claim_clash, got {codes}")
    bob.pin("resolve", "--confirm", k)
    codes = [f.get("check") for f in bob.codes()]
    check("merge_claim_clash" not in codes, "pin resolve --confirm clears it")
    mine = [t["key"] for t in bob.tickets("--mine")]
    check(k in mine, "pin ls --mine lists it for bob")


@scenario("closes-trailer")
def trailer(w, r, check):
    """A commit that says Closes-Pin closes the ticket when it reaches main."""
    w.fresh("trailer")
    alice = w.clone("alice")
    k = alice.new("Stream the importer")
    alice.commit("the ticket")
    alice.push()
    bob = w.clone("bob")
    bob.git("checkout", "-q", "-b", "stream-importer")
    (bob.path / "importer.txt").write_text("streams now\n")
    num = str(bob.show(k)["id"])
    bob.commit("Stream the importer", f"Closes-Pin: {num}")
    _, msg, _ = bob.git("log", "-1", "--format=%B")
    check(f"Closes-Pin: {k}" in msg, f"the number in the trailer was rewritten to the key: {msg.strip().splitlines()[-1]!r}")
    check(bob.show(k)["state"] == "TODO", "on a branch the ticket stays open")
    code, _, _ = bob.git("commit", "-q", "--allow-empty", "-m", "x", "-m", "Closes-Pin: 9999", ok=None)
    check(code != 0, "a trailer naming no ticket stops the commit")
    bob.push("stream-importer")
    alice.git("fetch", "-q", "origin")
    alice.git("merge", "-q", "--no-ff", "origin/stream-importer", "-m", "Merge stream-importer")
    check(alice.show(k)["state"] == "DONE", "merged to main: the ticket is DONE")
    _, log, _ = alice.pin("log", k)
    check("Stream the importer" in log, "pin log lists the commit")
    alice.commit("close the ticket")
    alice.push()


@scenario("credentials")
def credentials(w, r, check):
    """A credential is refused as it is typed, and at the commit."""
    w.fresh("credentials")
    alice = w.clone("alice")
    k = alice.new("Rotate the deploy token")
    p = alice.new("Alice's scratch", shared=False)
    before = alice.file_of(k).read_text()
    code, out, err = alice.pin("note", k, f"the token is {FAKE_GITHUB_TOKEN}", ok=None)
    check(code != 0, "a credential in a note on a shared ticket is refused")
    check(FAKE_GITHUB_TOKEN not in out + err, "the refusal does not print the token")
    check(alice.file_of(k).read_text() == before, "the ticket is unchanged")
    code, out, err = alice.pin("note", p, f"the token is {FAKE_GITHUB_TOKEN}", ok=None)
    check(code == 0 and "Warning" in err, "the same note on a private ticket is written, with a warning")
    code, out, err = alice.pin("share", p, ok=None)
    check(code != 0, "pin share refuses the private ticket that now holds it")
    code, out, err = alice.pin("todo", "--shared", f"use {FAKE_AWS_KEY} for the bucket", ok=None)
    check(code != 0 and FAKE_AWS_KEY not in out + err, "a credential in a new shared ticket's title is refused, unprinted")
    # by hand, past pin: the commit guard is the last line
    with open(alice.file_of(k), "a") as f:
        f.write(f"\npasted by hand: {FAKE_GITHUB_TOKEN}\n")
    alice.git("add", "-A")
    code, out, err = alice.git("commit", "-q", "-m", "oops", ok=None)
    check(code != 0, "the commit guard refuses a ticket with a credential pasted in by hand")
    check(FAKE_GITHUB_TOKEN not in out + err, "the guard does not print the token")
    codes = [f.get("check") for f in alice.codes()]
    check("credential_in_shared_ticket" in codes, f"pin doctor reports it, got {codes}")


@scenario("triage")
def triage(w, r, check):
    """A ticket from someone who is not a maintainer waits as PROPOSED."""
    w.fresh("triage")
    alice = w.clone("alice")
    alice.pin("triage", "on", "alice")
    own = alice.new("A maintainer's ticket", "pri:5")
    alice.commit("triage on")
    alice.push()
    carol = w.clone("carol")
    idea = carol.new("An outsider's idea", "pri:1")
    check(carol.show(idea)["state"] == "PROPOSED", "carol's shared ticket is born PROPOSED")
    quiet = carol.new("Carol's own note to self", shared=False)
    check(carol.show(quiet)["state"] == "TODO", "her private ticket is born as asked")
    other = carol.new("A second idea")
    carol.sync("carol proposes")
    alice.pull()
    tri = alice.json("triage")
    waiting = sorted(t.get("key") for t in tri.get("proposed") or [])
    check(waiting == sorted([idea, other]), f"pin triage lists both for alice, got {waiting}")
    nxt = alice.json("next")
    check((nxt.get("task") or {}).get("key") == own, "pin next picks the maintainer's ticket, not the pri-1 proposal")
    alice.pin("triage", "accept", idea)
    check(alice.show(idea)["state"] == "TODO", "accepted: it is TODO")
    check((alice.json("next").get("task") or {}).get("key") == idea, "and pin next now picks it")
    codes = [f.get("check") for f in alice.codes()]
    check("triage_bypassed" not in codes, "nothing is reported as bypassed")
    alice.commit("accept one")
    alice.push()
    carol.pull()
    carol.pin("todo", other)  # carol waves her own second idea through
    carol.sync("carol moves her own ticket on")
    alice.pull()
    found = [f for f in alice.codes() if f.get("check") == "triage_bypassed"]
    check(len(found) == 1, f"pin doctor reports the one ticket no maintainer accepted, got {len(found)}")


@scenario("events-and-next")
def events(w, r, check):
    """What a pull brought, and who gets which ticket."""
    w.fresh("events")
    alice = w.clone("alice")
    a = alice.new("First", "pri:1")
    b = alice.new("Second", "pri:2")
    c = alice.new("Blocked on first", "pri:3", f"depends:{alice.show(a)['id']}")
    alice.commit("three tickets")
    alice.push()
    bob = w.clone("bob")
    bob.pin("done", a)
    made = bob.new("Found along the way", f"from:{a}")
    bob.pin("assign", b, "alice")
    bob.sync("bob works")
    alice.pull()
    ev = alice.json("events", "--rev", "ORIG_HEAD")
    kinds = {(e.get("key"), e.get("kind")) for e in ev.get("events") or []}
    check((made, "created") in kinds, f"events --rev lists the ticket bob made: {sorted(kinds)}")
    check(any(k == a and kind in ("done", "state") for k, kind in kinds), "and the one he finished")
    check(any(k == b and kind == "assigned" for k, kind in kinds), "and the one handed to alice")
    check((c, "unblocked") in kinds, "and the one that finishing the first unblocked")
    shown = alice.show(made)
    check(shown.get("from") == a, f"the new ticket records where it came from, got {shown.get('from')!r}")
    check(alice.show(made)["id"] in (alice.show(a).get("spawned") or []), "and the parent lists it as spawned")
    # two agents on one machine, one actor name each
    first = alice.json("next", "--begin", actor="agent:one")
    second = alice.json("next", "--begin", actor="agent:two")
    k1, k2 = (first.get("task") or {}).get("key"), (second.get("task") or {}).get("key")
    check(k1 and k2 and k1 != k2, f"two agents asking for work get different tickets ({k1}, {k2})")


@scenario("set-and-retitle")
def set_retitle(w, r, check):
    """Several fields in one write, and a retitle, across the remote."""
    w.fresh("set")
    alice = w.clone("alice")
    k = alice.new("Tidy the importr")
    alice.commit("the ticket")
    alice.push()
    bob = w.clone("bob")
    before = bob.file_of(k).read_text()
    code, _, _ = bob.pin("set", k, "--pri", "2", "--state", "nonsense", ok=None)
    check(code != 0 and bob.file_of(k).read_text() == before, "pin set with one bad field writes nothing")
    bob.pin("set", k, "--pri", "2", "--add-tag", "cleanup", "--state", "begun", "--note", "started on it")
    bob.pin("retitle", k, "Tidy the importer")
    name = bob.file_of(k).name
    check("importr" in name, f"a shared ticket keeps its file name on a retitle ({name})")
    bob.sync("bob sets and retitles")
    alice.pull()
    t = alice.show(k)
    check(t["title"] == "Tidy the importer" and t.get("priority") == 2 and t["state"] == "BEGUN"
          and "cleanup" in (t.get("tags") or []), "alice sees every field bob set, and the new title")
    check(not alice.codes(), "pin doctor is clean")


def legacy_seed(seeder):
    """A scope as pin 1.3 left it: numbered files, no keys, not shared."""
    (seeder.path / ".punchlist").mkdir()
    (seeder.path / ".punchlist" / "config.yaml").write_text("next_id: 4\nid_width: 3\n")
    (seeder.path / "tasks").mkdir()
    for n, title, extra in ((1, "Old first", ""), (2, "Old second", "depends_on: [1]\n"), (3, "Old third", "")):
        slug = title.lower().replace(" ", "-")
        (seeder.path / "tasks" / f"{n:03d}-{slug}.md").write_text(
            f"---\nid: {n}\ntitle: {title}\nstate: TODO\n{extra}"
            f"created_at: 2026-01-0{n}T10:00:00Z\nupdated_at: 2026-01-0{n}T10:00:00Z\n---\n\n"
            f"# {title}\n\n## Log\n\n- 2026-01-0{n}T10:00:00Z: Created task\n")


@scenario("migration")
def migration(w, r, check):
    """Two checkouts migrate an old numbered scope apart, then meet."""
    w.fresh("migration", seed=legacy_seed)
    alice, bob = w.clone("alice", hooks=False), w.clone("bob", hooks=False)
    check(alice.show("2")["title"] == "Old second", "the old scope reads by number")
    alice.pin("keys", "--apply")
    bob.pin("keys", "--apply")
    alice.commit("migrate to keys")
    alice.push()
    bob.commit("migrate to keys")
    code, out, err = bob.pull(ok=None)
    check(code == 0, "the two migrations merge without a conflict" + ("" if code == 0 else f": {out}{err}"))
    for n, title in ((1, "Old first"), (2, "Old second"), (3, "Old third")):
        ta, tb = alice.show(str(n)), bob.show(str(n))
        check(ta["title"] == tb["title"] == title and ta["key"] == tb["key"],
              f"number {n} still means {title!r} in both, under one key")
    carol = w.clone("carol", hooks=False)
    check(carol.show("3")["title"] == "Old third", "a fresh clone answers to the old numbers too")
    _, plan, _ = alice.pin("keys", "--apply")
    alice.git("add", "-A")
    _, status, _ = alice.git("status", "--porcelain")
    check(status.strip() == "", "a second pin keys --apply changes nothing")
    check(not [f for f in alice.codes() if f.get("severity") in ("error", "warning")], "pin doctor has no errors")


# ---------------------------------------------------------------- GitHub only

def pr(w, c, branch, title):
    c.push(branch)
    _, url, _ = w.gh("pr", "create", "--repo", w.github, "--head", branch, "--base", "main",
                     "--title", title, "--body", "synthetic")
    return url.strip().splitlines()[-1]


def mergeable(w, url, want=None, tries=20):
    """GitHub works this out in the background; ask until it has an answer."""
    state = "UNKNOWN"
    for _ in range(tries):
        _, out, _ = w.gh("pr", "view", url, "--json", "mergeable")
        state = json.loads(out)["mergeable"]
        if state != "UNKNOWN" and (want is None or state == want):
            return state
        time.sleep(3)
    return state


def pr_with_trailer(w, r, check, how, commits):
    w.fresh(f"pr-{how}")
    alice = w.clone("alice")
    k = alice.new(f"Land by {how}")
    alice.commit("the ticket")
    alice.push()
    bob = w.clone("bob")
    bob.git("checkout", "-q", "-b", f"land-{how}")
    for i in range(commits - 1):
        (bob.path / f"part{i}.txt").write_text("work\n")
        bob.commit(f"Part {i + 1} of the work", f"Pin: {k}")
    (bob.path / "final.txt").write_text("done\n")
    bob.pin("note", k, "ready for review")
    bob.commit(f"Finish landing by {how}", f"Closes-Pin: {k}")
    url = pr(w, bob, f"land-{how}", f"Land by {how}")
    state = mergeable(w, url)
    check(state == "MERGEABLE", f"GitHub calls the pull request mergeable ({state})")
    w.gh("pr", "merge", url, f"--{how}")
    alice.pull()
    _, msg, _ = alice.git("log", "-1", "--format=%B", "origin/main")
    kept = f"Closes-Pin: {k}" in msg
    _, trailers, _ = alice.git("log", "-1", "--format=%(trailers:key=Closes-Pin,valueonly)", "origin/main")
    state = alice.show(k)["state"]
    if how == "merge":
        check(state == "DONE", f"after the pull, the ticket is DONE (it is {state})")
    else:
        r.findings.append(
            f"{how} merge of {commits} commit(s): the text 'Closes-Pin: {k}' "
            f"{'is' if kept else 'is NOT'} in the commit on main; git "
            f"{'reads' if trailers.strip() else 'does NOT read'} it as a trailer; "
            f"after the pull the ticket is {state}.")
        check(state == "DONE", f"after the pull, the ticket is DONE (it is {state})")
    check("ready for review" in alice.show(k).get("body", ""), "the ticket change in the pull request arrived")


@scenario("pr-merge-commit", github=True)
def pr_merge(w, r, check):
    """A pull request merged with a merge commit closes its ticket."""
    pr_with_trailer(w, r, check, "merge", 2)


@scenario("pr-squash-one-commit", github=True)
def pr_squash1(w, r, check):
    """Squash of a one-commit pull request: does the trailer survive?"""
    pr_with_trailer(w, r, check, "squash", 1)


@scenario("pr-squash-many-commits", github=True)
def pr_squash3(w, r, check):
    """Squash of several commits: GitHub writes the message itself."""
    pr_with_trailer(w, r, check, "squash", 3)


@scenario("pr-rebase", github=True)
def pr_rebase(w, r, check):
    """Rebase merge: new commit ids, same messages."""
    pr_with_trailer(w, r, check, "rebase", 2)


@scenario("pr-two-on-one-ticket", github=True)
def pr_conflict(w, r, check):
    """Two pull requests change one ticket. The merge button has no driver."""
    w.fresh("pr-conflict")
    alice = w.clone("alice")
    k = alice.new("Touched by two pull requests")
    alice.commit("the ticket")
    alice.push()
    bob, carol = w.clone("bob"), w.clone("carol")
    urls = {}
    for c in (bob, carol):
        c.git("checkout", "-q", "-b", f"{c.name}-work")
        (c.path / f"{c.name}.txt").write_text("work\n")
        c.pin("note", k, f"{c.name} was here")
        c.commit(f"{c.name}'s work", f"Pin: {k}")
        urls[c.name] = pr(w, c, f"{c.name}-work", f"{c.name}'s work")
    check(mergeable(w, urls["bob"]) == "MERGEABLE", "the first pull request is mergeable")
    w.gh("pr", "merge", urls["bob"], "--merge")
    state = mergeable(w, urls["carol"], want="CONFLICTING")
    r.findings.append(
        f"With one pull request merged, GitHub reports the other as {state}. "
        "The merge driver lives in each clone, so the forge merges tickets as plain text.")
    # the way through: merge main into the branch locally, where the driver runs
    carol.git("fetch", "-q", "origin")
    code, out, _ = carol.pin("mergeable", "--json", ok=None)
    named = [t.get("key") for t in json.loads(out).get("tickets") or []]
    check(code == 1 and named == [k], f"pin mergeable names the ticket before GitHub is asked ({named})")
    (carol.path / "carol.txt").write_text("more work\n")
    carol.commit("more of carol's work")
    _, _, err = carol.push("carol-work")
    check("git merge origin/main" in err, "a push from the branch prints the warning and the way through")
    code, out, err = carol.git("merge", "-q", "origin/main", "-m", "Merge main", ok=None)
    check(code == 0, "merging main into the branch locally goes through, with the driver" + ("" if code == 0 else f": {out}{err}"))
    check(carol.pin("mergeable", ok=None)[0] == 0, "pin mergeable then has nothing to settle")
    carol.push("carol-work")
    state = mergeable(w, urls["carol"], want="MERGEABLE")
    check(state == "MERGEABLE", f"after that push the second pull request is mergeable ({state})")
    w.gh("pr", "merge", urls["carol"], "--merge")
    alice.pull()
    body = alice.show(k).get("body", "")
    check("bob was here" in body and "carol was here" in body and "<<<<<<<" not in body,
          "main ends with both notes on the ticket")


@scenario("pr-outsider-proposes", github=True)
def pr_triage(w, r, check):
    """An outsider's pull request carries a new ticket; it lands PROPOSED."""
    w.fresh("pr-triage")
    alice = w.clone("alice")
    alice.pin("triage", "on", "alice")
    alice.commit("triage on")
    alice.push()
    carol = w.clone("carol")
    carol.git("checkout", "-q", "-b", "carol-idea")
    idea = carol.new("Support a dark mode")
    (carol.path / "dark.txt").write_text("a start\n")
    carol.commit("Start on a dark mode", f"Pin: {idea}")
    url = pr(w, carol, "carol-idea", "Start on a dark mode")
    mergeable(w, url)
    w.gh("pr", "merge", url, "--squash")
    alice.pull()
    check(alice.show(idea)["state"] == "PROPOSED", "the ticket that arrived with the pull request is PROPOSED")
    waiting = [t.get("key") for t in alice.json("triage").get("proposed") or []]
    check(waiting == [idea], "pin triage lists it for the maintainer")
    ev = alice.json("events", "--rev", "ORIG_HEAD")
    check(any(e.get("key") == idea and e.get("kind") == "created" for e in ev.get("events") or []),
          "pin events --rev ORIG_HEAD reports it as created")


# ---------------------------------------------------------------- driver

def ensure_scratch(repo):
    # the remote is always git@github.com:OWNER/REPO, so the check must be of
    # that same repository: one owner, one name, and gh held to github.com
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+", repo) or repo.endswith(".git"):
        sys.exit(f"--github takes OWNER/REPO, not {repo!r}")
    os.environ["GH_HOST"] = "github.com"
    p = subprocess.run(["gh", "repo", "view", repo, "--json", "description,isPrivate"],
                       capture_output=True, text=True)
    if p.returncode != 0:
        subprocess.run(["gh", "repo", "create", repo, "--private", "--description", MARKER], check=True)
        print(f"created private scratch repository {repo}")
        return
    info = json.loads(p.stdout)
    if info.get("description") != MARKER:
        sys.exit(f"{repo} exists and is not marked as a scratch repository; refusing to reset it.\n"
                 f"Its description must be exactly: {MARKER}")
    if not info.get("isPrivate"):
        sys.exit(f"{repo} is public; refusing to use it.")


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--pin", help="the pin binary to test (default: build this checkout)")
    ap.add_argument("--github", metavar="OWNER/REPO", help="use a private scratch repository on GitHub as the remote")
    ap.add_argument("--only", action="append", default=[], help="run scenarios whose name contains this (repeatable)")
    ap.add_argument("--keep", action="store_true", help="keep the clones for inspection")
    ap.add_argument("--report", help="write the results as JSON to this file")
    ap.add_argument("-v", "--verbose", action="store_true", help="print every command")
    ap.add_argument("--list", action="store_true", help="list the scenarios and exit")
    args = ap.parse_args()

    if args.list:
        for name, gh, fn in SCENARIOS:
            print(f"{name:28} {'github ' if gh else '       '}{fn.__doc__.strip()}")
        return 0

    base = Path(tempfile.mkdtemp(prefix="pin-e2e-")).resolve()
    pin_bin = args.pin
    if not pin_bin:
        repo = Path(__file__).resolve().parent.parent
        pin_bin = str(base / "bin" / "pin")
        subprocess.run(["go", "build", "-ldflags", "-X punchlist/cmd.Version=1.4.0", "-o", pin_bin, "."],
                       cwd=repo, check=True)
    pin_bin = str(Path(pin_bin).resolve())
    version = subprocess.run([pin_bin, "--version"], capture_output=True, text=True).stdout.strip()
    if args.github:
        ensure_scratch(args.github)
    print(f"pin: {version}   remote: {args.github or 'local bare repository'}   work: {base}\n")

    w = World(pin_bin, base, github=args.github, verbose=args.verbose)
    results = []
    for name, needs_github, fn in SCENARIOS:
        if args.only and not any(o in name for o in args.only):
            continue
        if needs_github and not args.github:
            continue
        r = Result(name)
        start, mark = time.time(), len(w.log)

        def check(cond, text, r=r):
            r.checks.append((bool(cond), text))

        try:
            fn(w, r, check)
        except Failed as exc:
            r.error = str(exc)
        except Exception as exc:  # a broken scenario is a failure, not a crash of the run
            r.error = f"{type(exc).__name__}: {exc}"
        r.seconds = time.time() - start
        results.append(r)
        print(f"{'PASS' if r.ok else 'FAIL'}  {name}  ({len(r.checks)} checks, {r.seconds:.1f}s)")
        for ok, text in r.checks:
            if not ok:
                print(f"      not so: {text}")
        if r.error:
            print("      stopped: " + r.error.strip().replace("\n", "\n               "))
        for f in r.findings:
            print(f"      note: {f}")
        if not r.ok and not args.verbose:
            (base / f"{name}.log").write_text("\n".join(w.log[mark:]) + "\n")
            print(f"      commands: {base / (name + '.log')}")

    failed = [r for r in results if not r.ok]
    total = sum(len(r.checks) for r in results)
    print(f"\n{len(results) - len(failed)} of {len(results)} scenarios passed, {total} checks.")
    if args.report:
        Path(args.report).write_text(json.dumps({
            "pin": version, "remote": args.github or "local", "scenarios": [
                {"name": r.name, "ok": r.ok, "seconds": round(r.seconds, 1), "error": r.error,
                 "checks": [{"ok": ok, "text": t} for ok, t in r.checks], "findings": r.findings}
                for r in results]}, indent=2) + "\n")
    if not args.keep and not failed:
        shutil.rmtree(base, ignore_errors=True)
    else:
        print(f"clones kept in {base}")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
