"""Unit tests for the tfansible.harness.spawn action plugin.

Run with pytest (ansible-test units) or plain unittest; see the collection README.
"""

from __future__ import annotations

import unittest
from unittest import mock

from ansible.playbook.task import Task

from ansible_collections.tfansible.harness.plugins.action import spawn

LINEAGE = {
    "tfansible_run_id": "r-web",
    "tfansible_root_run_id": "r-root",
    "tfansible_depth": 0,
    "tfansible_max_depth": 3,
    "tfansible_budget": 10,
}

RECORD_FIELDS = {"child_run_id", "playbook", "depth", "max_depth", "budget", "status"}


def lineage(**over):
    v = dict(LINEAGE)
    v.update(over)
    return v


def without(name):
    v = lineage()
    del v[name]
    return v


class AcceptedTest(unittest.TestCase):
    def test_request_has_every_field(self):
        got = spawn.plan_spawn(lineage(), "r-web-canary-1", "canary.yml", "web1", {"canary": True})
        self.assertEqual(
            got,
            {
                "child_run_id": "r-web-canary-1",
                "playbook": "canary.yml",
                "depth": 1,
                "max_depth": 3,
                "budget": 10,
                "status": "ok",
                "request": {
                    "child_run_id": "r-web-canary-1",
                    "parent_run_id": "r-web",
                    "root_run_id": "r-root",
                    "playbook": "canary.yml",
                    "limit": "web1",
                    "extra_vars": {"canary": True},
                    "depth": 1,
                    "max_depth": 3,
                    "budget": 10,
                },
            },
        )

    def test_limit_and_extra_vars_default_to_empty(self):
        req = spawn.plan_spawn(lineage(), "c", "c.yml")["request"]
        self.assertEqual((req["limit"], req["extra_vars"]), ("", {}))
        req = spawn.plan_spawn(lineage(), "c", "c.yml", None, None)["request"]
        self.assertEqual((req["limit"], req["extra_vars"]), ("", {}))

    def test_root_run_id_falls_back_to_run_id(self):
        for v in (without("tfansible_root_run_id"), lineage(tfansible_root_run_id="")):
            with self.subTest(root=v.get("tfansible_root_run_id")):
                self.assertEqual(spawn.plan_spawn(v, "c", "c.yml")["request"]["root_run_id"], "r-web")

    def test_depth_up_to_max_depth_accepted(self):
        got = spawn.plan_spawn(lineage(tfansible_depth=2), "c", "c.yml")
        self.assertEqual((got["status"], got["depth"], got["request"]["depth"]), ("ok", 3, 3))

    def test_max_depth_zero_is_unbounded(self):
        got = spawn.plan_spawn(lineage(tfansible_depth=40, tfansible_max_depth=0), "c", "c.yml")
        self.assertEqual((got["status"], got["depth"], got["max_depth"]), ("ok", 41, 0))

    def test_budget_one_accepted(self):
        got = spawn.plan_spawn(lineage(tfansible_budget=1), "c", "c.yml")
        self.assertEqual((got["status"], got["budget"], got["request"]["budget"]), ("ok", 1, 1))

    def test_string_lineage_ints_accepted(self):
        got = spawn.plan_spawn(
            lineage(tfansible_depth="1", tfansible_max_depth="3", tfansible_budget="2"), "c", "c.yml"
        )
        self.assertEqual((got["depth"], got["max_depth"], got["budget"]), (2, 3, 2))

    def test_extra_vars_are_copied(self):
        ev = {"a": 1}
        got = spawn.plan_spawn(lineage(), "c", "c.yml", "", ev)
        ev["b"] = 2
        self.assertEqual(got["request"]["extra_vars"], {"a": 1})


class RejectedTest(unittest.TestCase):
    def assertRejected(self, got, message, depth=1, max_depth=3, budget=10, child="c"):
        self.assertEqual(
            got,
            {
                "child_run_id": child,
                "playbook": "c.yml",
                "depth": depth,
                "max_depth": max_depth,
                "budget": budget,
                "status": "failed",
                "message": message,
            },
        )
        self.assertNotIn("request", got)
        self.assertTrue(got["message"].startswith("rejected: "))

    def test_self_spawn(self):
        self.assertRejected(
            spawn.plan_spawn(lineage(), "r-web", "c.yml"),
            "rejected: child_run_id 'r-web' equals this run's tfansible_run_id",
            child="r-web",
        )

    def test_too_deep(self):
        self.assertRejected(
            spawn.plan_spawn(lineage(tfansible_depth=3), "c", "c.yml"),
            "rejected: child depth 4 exceeds tfansible_max_depth 3",
            depth=4,
        )

    def test_budget_exhausted(self):
        self.assertRejected(
            spawn.plan_spawn(lineage(tfansible_budget=0), "c", "c.yml"),
            "rejected: budget exhausted (tfansible_budget 0)",
            budget=0,
        )

    def test_absent_budget_is_exhausted(self):
        self.assertRejected(
            spawn.plan_spawn(without("tfansible_budget"), "c", "c.yml"),
            "rejected: budget exhausted (tfansible_budget 0)",
            budget=0,
        )

    def test_self_spawn_wins_over_depth_and_budget(self):
        got = spawn.plan_spawn(lineage(tfansible_depth=3, tfansible_budget=0), "r-web", "c.yml")
        self.assertRejected(
            got,
            "rejected: child_run_id 'r-web' equals this run's tfansible_run_id",
            depth=4,
            budget=0,
            child="r-web",
        )

    def test_depth_wins_over_budget(self):
        got = spawn.plan_spawn(lineage(tfansible_depth=3, tfansible_budget=0), "c", "c.yml")
        self.assertRejected(got, "rejected: child depth 4 exceeds tfansible_max_depth 3", depth=4, budget=0)


class InvalidTest(unittest.TestCase):
    def assertInvalid(self, regex, v, child="c", playbook="c.yml", limit=None, extra_vars=None):
        with self.assertRaisesRegex(spawn.SpawnInvalid, regex):
            spawn.plan_spawn(v, child, playbook, limit, extra_vars)

    def test_missing_or_malformed_run_id(self):
        self.assertInvalid("no valid tfansible_run_id", without("tfansible_run_id"))
        for bad in ("", "../x", 7):
            with self.subTest(run_id=bad):
                self.assertInvalid("no valid tfansible_run_id", lineage(tfansible_run_id=bad))

    def test_malformed_root_run_id(self):
        self.assertInvalid("tfansible_root_run_id must match", lineage(tfansible_root_run_id="a/b"))

    def test_malformed_child_run_id(self):
        for bad in ("", "../x", "a/b", ".hidden", "-x", "a b", "x" * 129, None):
            with self.subTest(child=bad):
                self.assertInvalid("child_run_id must match", lineage(), child=bad)

    def test_empty_playbook(self):
        for bad in ("", "  ", None):
            with self.subTest(playbook=bad):
                self.assertInvalid("playbook must be a non-empty string", lineage(), playbook=bad)

    def test_non_dict_extra_vars(self):
        for bad in ([], "a=1", 3):
            with self.subTest(extra_vars=bad):
                self.assertInvalid("extra_vars must be a dict", lineage(), extra_vars=bad)

    def test_tfansible_key_in_extra_vars(self):
        self.assertInvalid(
            "may not set tfansible_\\* keys, got tfansible_budget",
            lineage(),
            extra_vars={"ok": 1, "tfansible_budget": 99},
        )

    def test_bad_lineage_ints(self):
        for name in ("tfansible_depth", "tfansible_max_depth", "tfansible_budget"):
            for bad in (-1, "x", True, 1.5):
                with self.subTest(name=name, value=bad):
                    self.assertInvalid(name + " must be a non-negative integer", lineage(**{name: bad}))

    def test_invalid_beats_rejection(self):
        # A self-spawn with a bad lineage integer is invalid, not rejected.
        self.assertInvalid("tfansible_budget must be", lineage(tfansible_budget=-1), child="r-web")


def action(args, check_mode=False):
    task = Task()
    task.args = args
    task.action = "tfansible.harness.spawn"
    task.check_mode = check_mode
    conn = mock.MagicMock()
    conn._shell.tmpdir = None
    # The task vars here are already plain values; the smoke playbook covers templating.
    templar = mock.MagicMock()
    templar.template.side_effect = lambda value: value
    return spawn.ActionModule(task, conn, mock.MagicMock(), mock.MagicMock(), templar, mock.MagicMock())


class ActionModuleTest(unittest.TestCase):
    def test_accepted_returns_changed_and_record(self):
        res = action({"child_run_id": "c1", "playbook": "c.yml"}).run(task_vars=lineage())
        self.assertTrue(res["changed"])
        self.assertFalse(res.get("failed", False))
        rec = res[spawn.SPAWN_KEY]
        self.assertEqual(set(rec), RECORD_FIELDS | {"request"})
        self.assertEqual(rec["status"], "ok")
        self.assertEqual(rec["request"]["parent_run_id"], "r-web")
        self.assertEqual((rec["request"]["limit"], rec["request"]["extra_vars"]), ("", {}))

    def test_limit_and_extra_vars_pass_through(self):
        res = action(
            {"child_run_id": "c1", "playbook": "c.yml", "limit": "web1", "extra_vars": {"x": "y"}}
        ).run(task_vars=lineage())
        req = res[spawn.SPAWN_KEY]["request"]
        self.assertEqual((req["limit"], req["extra_vars"]), ("web1", {"x": "y"}))

    def test_rejected_fails_with_record(self):
        res = action({"child_run_id": "c1", "playbook": "c.yml"}).run(task_vars=lineage(tfansible_budget=0))
        msg = "rejected: budget exhausted (tfansible_budget 0)"
        self.assertTrue(res["failed"])
        self.assertFalse(res["changed"])
        self.assertEqual(res["msg"], msg)
        rec = res[spawn.SPAWN_KEY]
        self.assertEqual(set(rec), RECORD_FIELDS | {"message"})
        self.assertEqual((rec["status"], rec["message"]), ("failed", msg))

    def test_invalid_lineage_fails_without_record(self):
        res = action({"child_run_id": "c1", "playbook": "c.yml"}).run(task_vars=without("tfansible_run_id"))
        self.assertTrue(res["failed"])
        self.assertIn("no valid tfansible_run_id", res["msg"])
        self.assertNotIn(spawn.SPAWN_KEY, res)

    def test_reserved_extra_var_fails_without_record(self):
        res = action(
            {"child_run_id": "c1", "playbook": "c.yml", "extra_vars": {"tfansible_depth": 0}}
        ).run(task_vars=lineage())
        self.assertTrue(res["failed"])
        self.assertIn("may not set tfansible_* keys", res["msg"])
        self.assertNotIn(spawn.SPAWN_KEY, res)

    def test_non_dict_extra_vars_fails_without_record(self):
        res = action({"child_run_id": "c1", "playbook": "c.yml", "extra_vars": [1]}).run(task_vars=lineage())
        self.assertTrue(res["failed"])
        self.assertNotIn(spawn.SPAWN_KEY, res)

    def test_missing_required_argument(self):
        res = action({"child_run_id": "c1"}).run(task_vars=lineage())
        self.assertTrue(res["failed"])
        self.assertIn("missing required arguments: playbook", res["msg"])
        self.assertNotIn(spawn.SPAWN_KEY, res)

    def test_budget_argument_is_gone(self):
        res = action({"child_run_id": "c1", "playbook": "c.yml", "budget": 1}).run(task_vars=lineage())
        self.assertTrue(res["failed"])
        self.assertIn("Invalid options", res["msg"])
        self.assertNotIn(spawn.SPAWN_KEY, res)

    def test_check_mode_skips(self):
        res = action({"child_run_id": "c1", "playbook": "c.yml"}, check_mode=True).run(task_vars=lineage())
        self.assertTrue(res["skipped"])
        self.assertNotIn(spawn.SPAWN_KEY, res)


if __name__ == "__main__":
    unittest.main()
