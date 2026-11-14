"""Unit tests for the tfansible.harness.spawn action plugin.

Run with pytest (ansible-test units) or plain unittest; see the collection README.
"""

from __future__ import annotations

import unittest
from unittest import mock

from ansible.playbook.task import Task

from ansible_collections.tfansible.harness.plugins.action import spawn

LINEAGE = {
    "tfansible_run_id": "root",
    "tfansible_parent_run_id": "",
    "tfansible_root_run_id": "root",
    "tfansible_depth": 0,
    "tfansible_max_depth": 3,
    "tfansible_budget": 4,
}

SPAWN_FIELDS = {"child_run_id", "playbook", "depth", "max_depth", "budget"}


def lineage(**over):
    v = dict(LINEAGE)
    v.update(over)
    return v


class PlanSpawnTest(unittest.TestCase):
    def test_record_has_the_lineage_plugin_shape(self):
        got = spawn.plan_spawn(lineage(), "root-child-1", "child.yml", 2)
        self.assertEqual(
            got,
            {"child_run_id": "root-child-1", "playbook": "child.yml", "depth": 1, "max_depth": 3, "budget": 2},
        )
        self.assertEqual(set(got), SPAWN_FIELDS)

    def test_depth_is_parent_plus_one_up_to_max_depth(self):
        got = spawn.plan_spawn(lineage(tfansible_depth=2), "c", "c.yml", 1)
        self.assertEqual(got["depth"], 3)

    def test_refused_when_depth_plus_one_exceeds_max_depth(self):
        with self.assertRaisesRegex(spawn.SpawnRefused, "child depth 4 exceeds tfansible_max_depth 3"):
            spawn.plan_spawn(lineage(tfansible_depth=3), "c", "c.yml", 1)

    def test_max_depth_zero_is_unbounded(self):
        got = spawn.plan_spawn(lineage(tfansible_depth=40, tfansible_max_depth=0), "c", "c.yml", 1)
        self.assertEqual((got["depth"], got["max_depth"]), (41, 0))

    def test_budget_zero_refused(self):
        with self.assertRaisesRegex(spawn.SpawnRefused, "budget must be at least 1, got 0"):
            spawn.plan_spawn(lineage(), "c", "c.yml", 0)

    def test_negative_budget_refused(self):
        with self.assertRaisesRegex(spawn.SpawnRefused, "at least 1"):
            spawn.plan_spawn(lineage(), "c", "c.yml", -1)

    def test_budget_carved_out_of_parent(self):
        self.assertEqual(spawn.plan_spawn(lineage(), "c", "c.yml", 4)["budget"], 4)
        with self.assertRaisesRegex(spawn.SpawnRefused, "budget 5 exceeds this run's tfansible_budget 4"):
            spawn.plan_spawn(lineage(), "c", "c.yml", 5)

    def test_parent_without_budget_cannot_spawn(self):
        v = lineage()
        del v["tfansible_budget"]
        with self.assertRaisesRegex(spawn.SpawnRefused, "tfansible_budget 0"):
            spawn.plan_spawn(v, "c", "c.yml", 1)

    def test_bool_budget_refused(self):
        with self.assertRaisesRegex(spawn.SpawnRefused, "budget must be an integer"):
            spawn.plan_spawn(lineage(), "c", "c.yml", True)

    def test_child_run_id_equal_to_own_run_id_refused(self):
        with self.assertRaisesRegex(spawn.SpawnRefused, "equals this run's tfansible_run_id"):
            spawn.plan_spawn(lineage(), "root", "c.yml", 1)

    def test_unsafe_child_run_id_refused(self):
        for bad in ("", "../x", "a/b", ".hidden", "-x", "a b", "x" * 129, None):
            with self.subTest(child=bad), self.assertRaisesRegex(spawn.SpawnRefused, "child_run_id must match"):
                spawn.plan_spawn(lineage(), bad, "c.yml", 1)

    def test_empty_playbook_refused(self):
        with self.assertRaisesRegex(spawn.SpawnRefused, "playbook must be a non-empty string"):
            spawn.plan_spawn(lineage(), "c", "  ", 1)

    def test_missing_run_id_refused(self):
        v = lineage()
        del v["tfansible_run_id"]
        with self.assertRaisesRegex(spawn.SpawnRefused, "no valid tfansible_run_id"):
            spawn.plan_spawn(v, "c", "c.yml", 1)

    def test_string_lineage_ints_accepted(self):
        got = spawn.plan_spawn(
            lineage(tfansible_depth="1", tfansible_max_depth="3", tfansible_budget="2"), "c", "c.yml", 2
        )
        self.assertEqual((got["depth"], got["max_depth"], got["budget"]), (2, 3, 2))

    def test_bad_lineage_ints_refused(self):
        for name in ("tfansible_depth", "tfansible_max_depth", "tfansible_budget"):
            for bad in (-1, "x", True, 1.5):
                with self.subTest(name=name, value=bad), self.assertRaisesRegex(
                    spawn.SpawnRefused, name + " must be a non-negative integer"
                ):
                    spawn.plan_spawn(lineage(**{name: bad}), "c", "c.yml", 1)


def action(args, check_mode=False):
    task = Task()
    task.args = args
    task.action = "tfansible.harness.spawn"
    task.check_mode = check_mode
    conn = mock.MagicMock()
    conn._shell.tmpdir = None
    return spawn.ActionModule(task, conn, mock.MagicMock(), mock.MagicMock(), mock.MagicMock(), mock.MagicMock())


class ActionModuleTest(unittest.TestCase):
    def test_valid_spawn_fails_not_implemented_without_record(self):
        res = action({"child_run_id": "c1", "playbook": "c.yml", "budget": 1}).run(task_vars=lineage())
        self.assertTrue(res["failed"])
        self.assertIn("starting the child run is not implemented", res["msg"])
        self.assertNotIn(spawn.SPAWN_KEY, res)

    def test_rule_violation_fails_with_reason(self):
        res = action({"child_run_id": "c1", "playbook": "c.yml", "budget": 0}).run(task_vars=lineage())
        self.assertTrue(res["failed"])
        self.assertIn("budget must be at least 1", res["msg"])
        self.assertNotIn(spawn.SPAWN_KEY, res)

    def test_budget_string_coerced_by_argument_spec(self):
        res = action({"child_run_id": "c1", "playbook": "c.yml", "budget": "9"}).run(task_vars=lineage())
        self.assertIn("exceeds this run's tfansible_budget 4", res["msg"])

    def test_missing_required_argument(self):
        res = action({"child_run_id": "c1", "playbook": "c.yml"}).run(task_vars=lineage())
        self.assertTrue(res["failed"])
        self.assertIn("missing required arguments: budget", res["msg"])

    def test_unknown_argument(self):
        res = action({"child_run_id": "c1", "playbook": "c.yml", "budget": 1, "depth": 2}).run(task_vars=lineage())
        self.assertTrue(res["failed"])
        self.assertIn("Invalid options", res["msg"])

    def test_check_mode_skips(self):
        res = action({"child_run_id": "c1", "playbook": "c.yml", "budget": 1}, check_mode=True).run(task_vars=lineage())
        self.assertTrue(res["skipped"])
        self.assertNotIn(spawn.SPAWN_KEY, res)

    def test_success_returns_exactly_the_spawn_record(self):
        # The success path is unreachable until start_child_run is defined;
        # patch it to pin the result shape the lineage plugin reads.
        with mock.patch.object(spawn, "start_child_run"):
            res = action({"child_run_id": "c1", "playbook": "c.yml", "budget": 2}).run(task_vars=lineage())
        self.assertTrue(res["changed"])
        self.assertNotIn("failed", res)
        self.assertEqual(
            res[spawn.SPAWN_KEY],
            {"child_run_id": "c1", "playbook": "c.yml", "depth": 1, "max_depth": 3, "budget": 2},
        )


if __name__ == "__main__":
    unittest.main()
