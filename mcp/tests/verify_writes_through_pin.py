"""End-to-end check that the MCP server writes only through pin (pin #20).

Run: mcp/.venv/bin/python3 mcp/tests/verify_writes_through_pin.py
Uses a throwaway store in a temp dir and the pin on PATH (or PUNCHLIST_PIN_BIN
for the server side). Exits non-zero on any failure.

A: a stale next_id allocates above the on-disk floor through the MCP.
B: create and update are refused, and the file untouched, while the project
   write lock is held.
C: 15 MCP notes raced against 15 CLI notes on one task lose nothing.
D: with a pin that mints keys, an MCP create carries the key pin wrote.
E: in a sharing scope the MCP creates, reads and updates private tickets.
F: with a pin older than 1.4.0, every create in a sharing scope is refused and
   nothing is written, whether or not a visibility was asked for.
D and E need pin 1.4.0+; F needs an older pin. One run cannot cover both: run
it once with each (PATH and PUNCHLIST_PIN_BIN) and read the SKIPPED list.
"""
import asyncio, json, os, re, shutil, subprocess, sys, tempfile, threading
from pathlib import Path
sys.path.insert(0, str(Path(__file__).resolve().parent.parent))
import server as S
from mcp.types import CallToolRequest, CallToolRequestParams

root = Path(tempfile.mkdtemp(prefix="pin-mcp-verify-")).resolve()
dom = root / "demo"; dom.mkdir()
def pin(*a): return subprocess.run(["pin", *a], cwd=dom, capture_output=True, text=True)
print("init:", pin("init").returncode)
for i in range(5): pin("todo", f"seed {i}")
cfg = dom/".punchlist"/"config.yaml"
cfg.write_text(re.sub(r"next_id: \d+", "next_id: 2", cfg.read_text()))
ws = S.PunchlistWorkspace(root); ws.refresh(); srv = S.build_server(ws)
h = srv.request_handlers[CallToolRequest]
def call(name, **args):
    r = asyncio.run(h(CallToolRequest(method="tools/call", params=CallToolRequestParams(name=name, arguments=args))))
    t = r.root.content[0].text
    try: return json.loads(t)
    except Exception: return {"error": "RAW: "+t}
dname = list(ws.domains)[0]
ok = True
skipped = []
def check(label, cond, detail=""):
    global ok; ok &= bool(cond); print(("PASS " if cond else "FAIL ")+label, detail)

# A: stale next_id floors off disk through the MCP
r = call("punchlist_create", domain=dname, title="via mcp")
check("A stale next_id allocates above disk floor", r.get("id") == 6, f"got {r.get('id')} {r.get('error','')}")
ids = sorted(int(p.name[:3]) for p in (dom/"tasks").glob("*.md"))
check("A no duplicate ids on disk", len(ids) == len(set(ids)), str(ids))

# B: MCP mutation respects a held project lock (held by this live pid)
lock = dom/".punchlist"/"write.lock"; lock.mkdir()
(lock/"owner.json").write_text(json.dumps({"pid": os.getpid(), "started_at": "2026-11-30T00:00:00Z"})+"\n")
f6 = next((dom/"tasks").glob("006-*.md")); before = f6.read_text()
r = call("punchlist_update", domain=dname, id=6, add_note="while locked")
check("B update refused while lock held", "busy" in json.dumps(r), json.dumps(r)[:120])
check("B file untouched while lock held", f6.read_text() == before)
c = call("punchlist_create", domain=dname, title="locked create")
check("B create refused while lock held", "busy" in json.dumps(c) and not list((dom/"tasks").glob("007-*")), json.dumps(c)[:100])
(lock/"owner.json").unlink(); lock.rmdir()

# C: race MCP notes against CLI notes on one task: every reported success is on disk
res = {}
def mcp_note(i):
    r = call("punchlist_update", domain=dname, id=6, add_note=f"mcp-{i}")
    res[f"mcp-{i}"] = "error" not in r
def cli_note(i):
    res[f"cli-{i}"] = pin("note", "6", f"cli-{i}").returncode == 0
ts = [threading.Thread(target=f, args=(i,)) for i in range(15) for f in (mcp_note, cli_note)]
[t.start() for t in ts]; [t.join() for t in ts]
txt = f6.read_text()
succ = [k for k, v in res.items() if v]; lost = [k for k in succ if not re.search(rf"\b{k}\b", txt)]
check("C no lost update in 30-way race", not lost, f"{len(succ)}/30 succeeded, lost={lost}")
check("C failures were reported, not silent", all((k in txt) == v or v for k, v in res.items()))
# D: a task created through the MCP carries a key minted by pin (pin #56).
# Needs a pin with keys (1.4.0+) on both sides; skipped otherwise.
if pin("keys", "on").returncode == 0:
    r = call("punchlist_create", domain=dname, title="keyed via mcp")
    newf = next((dom/"tasks").glob(f"{r.get('id', 0):03d}-*.md"), None)
    m = re.search(r"^key: (\S+)$", newf.read_text(), re.MULTILINE) if newf else None
    check("D MCP create wrote a key through pin", bool(m), str(r)[:100])
    check("D MCP reply relays the same key", bool(m) and r.get("key") == m.group(1), str(r.get("key")))
    g = call("punchlist_get", domain=dname, id=r.get("id"))
    check("D MCP read exposes the key", bool(m) and m.group(1) in json.dumps(g))
else:
    print("SKIP D keys: this pin has no `pin keys` (older than 1.4.0)")
    skipped.append("D")

# E: private tickets (pin #57). Needs pin 1.4.0+ and git; skipped otherwise.
if S._pin_version() >= (1, 4, 0) and shutil.which("git"):
    subprocess.run(["git", "init", "-q"], cwd=dom, capture_output=True)
    check("E share --init", pin("share", "--init").returncode == 0)
    cfg_before_sharing = cfg.read_text()
    r = call("punchlist_create", domain=dname, title="mcp private", visibility="private")
    priv = list((dom/"tasks"/"private").glob("*-mcp-private.md"))
    check("E visibility=private lands in tasks/private", len(priv) == 1 and r.get("visibility") == "private", str(r)[:120])
    r2 = call("punchlist_create", domain=dname, title="mcp shared", visibility="shared")
    shared = list((dom/"tasks").glob("*-mcp-shared.md"))
    check("E visibility=shared lands in tasks/", len(shared) == 1, str(r2)[:120])
    # a sharing scope names tasks by key and numbers them per checkout (pin #58)
    check("E new files are named by key and hold no number", priv[0].name.startswith(r.get("key", "?") + "-") and not re.search(r"^id:", priv[0].read_text(), re.MULTILINE), priv[0].name)
    check("E config.yaml counter is left alone by creates", "next_id" in cfg.read_text() and cfg.read_text() == cfg_before_sharing, "")
    g = call("punchlist_get", domain=dname, id=r.get("id"))
    check("E MCP finds a key-named ticket by its local number", g.get("id") == r.get("id") and g.get("key") == r.get("key"), str(g)[:120])
    check("E MCP says it is private", g.get("visibility") == "private", str(g.get("visibility")))
    u = call("punchlist_update", domain=dname, id=r.get("id"), add_note="note on private", state="BEGUN")
    check("E MCP can update a key-named private ticket", "error" not in u and "note on private" in priv[0].read_text() and "state: BEGUN" in priv[0].read_text(), str(u)[:120])
    r3 = call("punchlist_create", domain=dname, title="mcp dependent", visibility="private")
    dep = subprocess.run(["pin", "todo", "--private", "cli dependent", f"depends:{r.get('id')}"], cwd=dom, capture_output=True, text=True)
    depf = list((dom/"tasks"/"private").glob("*-cli-dependent.md"))
    check("E a dependency on a keyed task is stored by key", dep.returncode == 0 and depf and r.get("key", "?") in depf[0].read_text() and "depends_on_keys" in depf[0].read_text(), dep.stderr[:100])
    l = call("punchlist_list", domain=dname, limit=200)
    rows = {t.get("id"): t for t in l.get("tasks", [])}
    check("E list gives every task a number and marks both kinds", None not in rows and rows.get(r.get("id"), {}).get("visibility") == "private" and rows.get(r2.get("id"), {}).get("visibility") == "shared", str(sorted(k for k in rows if k is not None))[:80])
    depid = next((i for i, t in rows.items() if t.get("title") == "cli dependent"), None)
    check("E list shows the dependency as a number", rows.get(depid, {}).get("depends_on") == [r.get("id")], str(rows.get(depid, {}).get("depends_on")))
else:
    print("SKIP E privacy: needs pin 1.4.0 or later on PATH, and git")
    skipped.append("E")

# G: credentials (pin #68). Runs after E, in the sharing scope it set up. The
# tokens are assembled here so this file holds nothing a scanner would stop.
if "E" not in skipped:
    aws = "AKIA" + "IOSFODNN7" + "EXAMPLE"
    gh = "ghp_" + "a1B2" * 9
    n_before = len(list((dom/"tasks").rglob("*.md")))
    r = call("punchlist_create", domain=dname, title="use " + aws, visibility="shared")
    check("G shared create with a credential is refused", "error" in r and "not written" in r["error"], str(r)[:120])
    check("G the refusal does not repeat the credential", aws not in json.dumps(r), "")
    check("G the refusal is not an internal error", "Internal error" not in r.get("error", ""), r.get("error", "")[:80])
    check("G nothing was created", len(list((dom/"tasks").rglob("*.md"))) == n_before, "")
    r = call("punchlist_create", domain=dname, title="private with " + aws, visibility="private")
    check("G private create is written and the warning relayed", r.get("created") and any("Warning" in w for w in r.get("warnings", [])), str(r)[:160])
    check("G neither the reply nor the file name holds the credential", aws.lower() not in json.dumps(r).lower(), str(r)[:160])
    r = call("punchlist_create", domain=dname, title="clean title", visibility="shared", body="key " + gh)
    check("G a refused body says the ticket exists", "was created" in r.get("error", "") and gh not in json.dumps(r), str(r)[:160])
    r2 = call("punchlist_create", domain=dname, title="half applied", visibility="shared")
    half = list((dom/"tasks").glob("*-half-applied.md"))[0]
    half_before = half.read_text()
    u = call("punchlist_update", domain=dname, id=r2.get("id"), state="BEGUN", add_tags=[gh])
    check("G an update with a refused field changes nothing (pin #65)", "Nothing changed" in u.get("error", "") and gh not in json.dumps(u) and half.read_text() == half_before, str(u)[:200])
    u = call("punchlist_update", domain=dname, id=r2.get("id"), state="BEGUN", priority=2, add_tags=["a", "b"], add_note="all at once", priority_bogus=1)
    txt = half.read_text()
    check("G a valid multi-field update lands whole", "error" not in u and "state: BEGUN" in txt and "priority: 2" in txt and "all at once" in txt and "- a" in txt, str(u)[:200])
    u = call("punchlist_update", domain=dname, id=r2.get("id"), state="DONE", priority=99)
    check("G a bad last field names itself and leaves the state", "--pri" in u.get("error", "") and "state: BEGUN" in half.read_text(), str(u)[:200])
    u = call("punchlist_update", domain=dname, id=r2.get("id"), private_note="the bucket is acme-prod")
    g = call("punchlist_get", domain=dname, id=r2.get("id"))
    check("G a private note goes through pin and comes back on get (pin #69)", "error" not in u and any("acme-prod" in n for n in g.get("private_notes", [])) and "acme-prod" not in half.read_text(), str(u)[:160] + str(g.get("private_notes"))[:80])
    subprocess.run(["git", "add", "-f", "tasks/private"], cwd=dom, capture_output=True)
    u = call("punchlist_update", domain=dname, id=r2.get("id"), private_note="second")
    check("G a private note is refused, with pin's reason, while git tracks the private folder", "error" in u and "track" in u["error"], str(u)[:200])
    subprocess.run(["git", "rm", "-r", "-q", "--cached", "tasks/private"], cwd=dom, capture_output=True)
else:
    print("SKIP G credentials: needs E")
    skipped.append("G")

# H: triage and from (pin #63). Its own scope, so the settings above are not
# disturbed. PIN_ACTOR decides who the server's pin calls are made as.
if S._pin_version() >= (1, 4, 0):
    dom2 = root / "triaged"; dom2.mkdir()
    def pin2(*a, actor="maint@test"):
        return subprocess.run(["pin", *a], cwd=dom2, capture_output=True, text=True, env={**os.environ, "PIN_ACTOR": actor})
    pin2("init"); pin2("todo", "the parent"); pin2("triage", "on", "maint")
    ws._discover()
    d2 = next((n for n in ws.domains if n.endswith("triaged")), None)
    check("H second domain discovered", d2 is not None, str(list(ws.domains)))
    if d2:
        old_actor = os.environ.get("PIN_ACTOR")
        os.environ["PIN_ACTOR"] = "outsider@test"
        r = call("punchlist_create", domain=d2, title="found while working", **{"from": 1})
        check("H a contributor's create is held as PROPOSED and says so", r.get("created") and r.get("state") == "PROPOSED" and r.get("warnings"), str(r)[:200])
        g = call("punchlist_get", domain=d2, id=r.get("id"))
        check("H the ticket carries from and the state", g.get("state") == "PROPOSED" and str(g.get("from", "")) != "", str({k: g.get(k) for k in ("state", "from")}))
        os.environ["PIN_ACTOR"] = "maint@test"
        u = call("punchlist_update", domain=d2, id=r.get("id"), state="TODO")
        check("H a maintainer accepts through the MCP", "error" not in u and call("punchlist_get", domain=d2, id=r.get("id")).get("state") == "TODO", str(u)[:120])
        u = call("punchlist_update", domain=d2, id=r.get("id"), state="PROPOSED")
        check("H PROPOSED is a valid state for update", "error" not in u, str(u)[:120])
        if old_actor is None: os.environ.pop("PIN_ACTOR", None)
        else: os.environ["PIN_ACTOR"] = old_actor
else:
    print("SKIP H triage: needs pin 1.4.0 or later")
    skipped.append("H")

# F: an older pin must never write a scope that shares (pin #57). Runs when
# the pin on PATH is older than 1.4.0: the sharing scope is laid down by hand,
# as a newer pin on another host would have left it.
if S._pin_version() < (1, 4, 0):
    old_dom = root / "oldpin"; (old_dom/".punchlist").mkdir(parents=True); (old_dom/"tasks"/"private").mkdir(parents=True)
    (old_dom/".punchlist"/"config.yaml").write_text(cfg.read_text())
    (old_dom/".punchlist"/"collab.yaml").write_text("sharing: true\ndefault_visibility: private\nmin_pin: 1.4.0\n")
    ws._last_discover = 0.0; ws.refresh()
    oname = next(n for n, d in ws.domains.items() if d.root == old_dom)
    before = sorted(p.name for p in (old_dom/"tasks").rglob("*.md"))
    r1 = call("punchlist_create", domain=oname, title="default visibility through an old pin")
    r2 = call("punchlist_create", domain=oname, title="asked private through an old pin", visibility="private")
    after = sorted(p.name for p in (old_dom/"tasks").rglob("*.md"))
    check("F old pin: create with no visibility is refused in a sharing scope", "error" in r1 and "1.4.0" in json.dumps(r1), str(r1)[:140])
    check("F old pin: create with visibility is refused", "error" in r2, str(r2)[:140])
    check("F old pin: nothing was written", before == after, str(after))
else:
    print("SKIP F old-pin refusal: the pin on PATH is 1.4.0 or later")
    skipped.append("F")

d = pin("doctor"); check("doctor clean after race", d.returncode == 0, d.stdout.strip().splitlines()[-1])
verdict = "ALL RUN CHECKS PASS" if ok else "SOME FAILED"
if skipped:
    verdict += f" ({', '.join(skipped)} SKIPPED: run again with the other pin version to cover them)"
print(verdict)
sys.exit(0 if ok else 1)
