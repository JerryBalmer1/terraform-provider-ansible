"""Action plugin for tfansible.harness.spawn.

The spawn rules come from the provider's contract (``exec.Lineage`` in
internal/exec/target_contract.go): the spawning run's lineage arrives as the
``tfansible_*`` extra variables, never the environment; a child gets
depth + 1 and is refused when depth + 1 > max_depth; its budget is carved out
of the parent's and a budget of 0 is refused. The record returned on success
is the ``tfansible_spawn`` object the lineage plugin
(internal/lineage/plugin/ansible_runner_lineage) records from ``runner_on_ok``.

Starting the child run is not defined by any provider doc or contract (where
it runs, on which target, with what inventory and artifacts), so after every
rule passes this plugin fails with a not-implemented error and returns no
``tfansible_spawn`` record: a spawn that did not happen must never reach the
lineage.
"""

from __future__ import annotations

import re

from ansible.errors import AnsibleAction
from ansible.plugins.action import ActionBase

# exec.ExtraVar* in the provider.
EV_RUN_ID = "tfansible_run_id"
EV_PARENT_RUN_ID = "tfansible_parent_run_id"
EV_ROOT_RUN_ID = "tfansible_root_run_id"
EV_DEPTH = "tfansible_depth"
EV_MAX_DEPTH = "tfansible_max_depth"
EV_BUDGET = "tfansible_budget"

# The lineage plugin's SPAWN_KEY and lineage.SpawnResultKey in the provider.
SPAWN_KEY = "tfansible_spawn"

# runIDPattern in internal/provider/run_common.go: a run ID is a single safe
# path element and a valid runner ident.
RUN_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$")

ARGUMENT_SPEC = {
    "child_run_id": {"type": "str", "required": True},
    "playbook": {"type": "str", "required": True},
    "budget": {"type": "int", "required": True},
}

NOT_IMPLEMENTED = (
    "tfansible.harness.spawn: starting the child run is not implemented. The spawn "
    "of %r passed every lineage rule, but no provider contract defines how a child "
    "run is started (target, inventory, artifacts), so nothing was started and no "
    "tfansible_spawn record is returned."
)


class SpawnRefused(Exception):
    """A spawn broke a lineage rule or the run carries no usable lineage."""


class SpawnNotImplemented(Exception):
    """Starting a child run is not defined by the provider contract."""


def _lineage_int(task_vars, name):
    """A tfansible_* integer extra var: absent is 0 (the Go zero value that
    exec.Lineage.ExtraVars would have sent); an int or a decimal string is
    accepted (extra vars may arrive templated as strings)."""
    value = task_vars.get(name, 0)
    if isinstance(value, bool):
        raise SpawnRefused("%s must be a non-negative integer, got %r" % (name, value))
    if isinstance(value, str) and re.fullmatch(r"\d+", value.strip()):
        value = int(value.strip())
    if not isinstance(value, int) or value < 0:
        raise SpawnRefused("%s must be a non-negative integer, got %r" % (name, value))
    return value


def plan_spawn(task_vars, child_run_id, playbook, budget):
    """Apply the contract's spawn rules and return the tfansible_spawn record
    {child_run_id, playbook, depth, max_depth, budget}, or raise SpawnRefused.

    max_depth 0 means unbounded, as in sdk/event validate (the depth check
    applies only when max_depth > 0) and the lineage plugin, where an absent
    tfansible_max_depth reads as 0.
    """
    run_id = task_vars.get(EV_RUN_ID)
    if not isinstance(run_id, str) or not RUN_ID_RE.match(run_id):
        raise SpawnRefused(
            "this run has no valid %s extra variable (got %r); spawn needs the run "
            "lineage that terraform-provider-ansible passes as tfansible_* extra "
            "variables" % (EV_RUN_ID, run_id)
        )
    depth = _lineage_int(task_vars, EV_DEPTH)
    max_depth = _lineage_int(task_vars, EV_MAX_DEPTH)
    parent_budget = _lineage_int(task_vars, EV_BUDGET)

    if not isinstance(child_run_id, str) or not RUN_ID_RE.match(child_run_id):
        raise SpawnRefused(
            "child_run_id must match %s, got %r" % (RUN_ID_RE.pattern, child_run_id)
        )
    if child_run_id == run_id:
        raise SpawnRefused("child_run_id %r equals this run's %s" % (child_run_id, EV_RUN_ID))
    if not isinstance(playbook, str) or not playbook.strip():
        raise SpawnRefused("playbook must be a non-empty string")
    if isinstance(budget, bool) or not isinstance(budget, int):
        raise SpawnRefused("budget must be an integer, got %r" % (budget,))

    child_depth = depth + 1
    if max_depth > 0 and child_depth > max_depth:
        raise SpawnRefused(
            "spawn refused: child depth %d exceeds %s %d" % (child_depth, EV_MAX_DEPTH, max_depth)
        )
    if budget < 1:
        raise SpawnRefused("spawn refused: budget must be at least 1, got %d" % budget)
    if budget > parent_budget:
        raise SpawnRefused(
            "spawn refused: budget %d exceeds this run's %s %d (a child's budget is "
            "carved out of its parent's)" % (budget, EV_BUDGET, parent_budget)
        )
    return {
        "child_run_id": child_run_id,
        "playbook": playbook,
        "depth": child_depth,
        "max_depth": max_depth,
        "budget": budget,
    }


def start_child_run(spawn):
    """Start the child run described by spawn. UNDEFINED by the provider's
    docs and contracts, so it always raises SpawnNotImplemented."""
    raise SpawnNotImplemented(NOT_IMPLEMENTED % spawn["child_run_id"])


class ActionModule(ActionBase):
    TRANSFERS_FILES = False
    _VALID_ARGS = frozenset(ARGUMENT_SPEC)
    _requires_connection = False
    # Check mode semantics for a spawn are not defined: Ansible skips the task.
    _supports_check_mode = False

    def run(self, tmp=None, task_vars=None):
        result = {}
        try:
            result = super().run(tmp, task_vars)
            args = self.validate_argument_spec(argument_spec=ARGUMENT_SPEC)[1]
            spawn = plan_spawn(
                task_vars or {}, args["child_run_id"], args["playbook"], args["budget"]
            )
            start_child_run(spawn)
        except (SpawnRefused, SpawnNotImplemented) as e:
            result.update(failed=True, changed=False, msg=str(e))
            return result
        except AnsibleAction as e:
            # Invalid options or arguments (failed), check mode (skipped).
            result.update(e.result)
            return result
        result.update(changed=True)
        result[SPAWN_KEY] = spawn
        return result
