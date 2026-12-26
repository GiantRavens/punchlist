#!/usr/bin/env python3
"""Tick acceptance criteria through the Bridge ticket view, on a scratch scope.

    python3 scripts/test_bridge_view.py        # builds pin, needs Go

The view is loaded with the two modules the Bridge host supplies stubbed out.
"""
import os
import subprocess
import sys
import tempfile
import types
import unittest
from pathlib import Path

REPO = Path(__file__).resolve().parents[1]


def load_view(root: Path):
    lcars = types.SimpleNamespace(CSS_LINK="", SHELL_CLOSE="", PALETTE={"pale": ""},
                                  shell_open=lambda *a, **k: "")
    contexts = [{"id": "scratch", "label": "scratch", "root": root, "rel": "", "tasks": 1}]
    bridge = types.ModuleType("bridge")
    bridge.lcars = lcars
    domain = types.ModuleType("bridge.punchlist_domain")
    domain.load_board = lambda: types.SimpleNamespace(contexts=lambda: contexts)
    sys.modules.update({"bridge": bridge, "bridge.punchlist_domain": domain})
    sys.path.insert(0, str(REPO))
    import bridge_view
    return bridge_view


class AcceptanceFromTheTicketView(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.TemporaryDirectory()
        base = Path(cls.tmp.name)
        binary, cls.root = base / "pin", base / "scope"
        cls.root.mkdir()
        subprocess.run(["go", "build", "-o", str(binary), "."], cwd=REPO, check=True)
        os.environ["PIN_BIN"] = str(binary)
        os.environ.pop("PUNCHLIST_ROOT", None)
        for args in (["init"], ["todo", "one task"],
                     ["acceptance", "add", "1", "first <thing>"],
                     ["acceptance", "add", "1", "second"]):
            subprocess.run([str(binary), *args], cwd=cls.root, check=True, capture_output=True)
        cls.view = load_view(cls.root)

    @classmethod
    def tearDownClass(cls):
        cls.tmp.cleanup()

    def submit(self, want, index="1", text="first <thing>"):
        return self.view.mutate({"csrf": self.view.CSRF_TOKEN, "context": "scratch", "id": "1",
                                 "do": "check", "index": index, "want": want, "text": text})

    def page(self):
        return self.view.render_context(self.view.context("scratch"), selected=1)

    def test_tick_and_untick(self):
        self.assertIn("Acceptance 0/2", self.page())
        self.assertIn("first &lt;thing&gt;", self.page())
        _, back = self.submit("checked")
        self.assertEqual(back, "/punchlists/scratch/1")
        self.assertIn("Acceptance 1/2", self.page())
        # the same form sent twice leaves it ticked
        self.submit("checked")
        self.assertIn("Acceptance 1/2", self.page())
        self.submit("unchecked")
        self.assertIn("Acceptance 0/2", self.page())

    def test_stale_page_ticks_nothing(self):
        for index, text in (("2", "first <thing>"), ("9", "second")):
            with self.assertRaises(ValueError):
                self.submit("checked", index=index, text=text)
        self.assertIn("Acceptance 0/2", self.page())


if __name__ == "__main__":
    unittest.main()
