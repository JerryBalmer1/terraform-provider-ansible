"""Action plugin for tfansible.harness.spawn.

``spawn`` never starts a run. It checks a spawn against the spawning run's
lineage and returns a spawn request in the ``tfansible_spawn`` record; the
provider's spawn executor (internal/provider/spawn_exec.go) starts the child
after the spawning run finishes. The contract is the collection README,
section "Contract: the tfansible_spawn result".

The lineage arrives as the ``tfansible_*`` extra variables, never the
environment (``exec.Lineage`` in internal/exec/target_contract.go). The rules,
first failure wins:

- self-spawn: a ``child_run_id`` equal to ``tfansible_run_id`` is rejected;
- depth: the child gets ``tfansible_depth`` + 1 and is rejected when that
  exceeds ``tfansible_max_depth`` (0 is unbounded);
- budget: ``tfansible_budget`` is what the whole run tree has left; below 1
  is rejected.

An accepted spawn returns ``changed: true`` and a record with ``status: ok``
and a ``request``. A rejected spawn fails and still returns a record, with
``status: failed`` and ``message`` equal to ``msg``, so the lineage plugin
(``runner_on_failed``) and the live event mapper record it as a failed spawn
node. Invalid input fails without a record: there is no safe node id to record
it under.
"""

from __future__ import annotations

import re

from ansible.errors import AnsibleAction
from ansible.plugins.action import ActionBase

# exec.ExtraVar* in the provider.
EV_RUN_ID = "tfansible_run_id"
EV_ROOT_RUN_ID = "tfansible_root_run_id"
EV_DEPTH = "tfansible_depth"
EV_MAX_DEPTH = "tfansible_max_depth"
EV_BUDGET = "tfansible_budget"
LINEAGE_VARS = (EV_RUN_ID, EV_ROOT_RUN_ID, EV_DEPTH, EV_MAX_DEPTH, EV_BUDGET)

# Extra vars the request may not set: the provider owns the tfansible_ namespace.
RESERVED_PREFIX = "tfansible_"

# The lineage plugin's SPAWN_KEY and lineage.SpawnResultKey in the provider.
SPAWN_KEY = "tfansible_spawn"

STATUS_OK = "ok"
STATUS_FAILED = "failed"

# runIDPattern in internal/provider/run_common.go: a run ID is a single safe
# path element and a valid runner ident.
RUN_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$")

ARGUMENT_SPEC = {
    "child_run_id": {"type": "str", "required": True},
    "playbook": {"type": "str", "required": True},
    "limit": {"type": "str"},
    "extra_vars": {"type": "dict"},
}

# Rejection messages, as in the README's table.
MSG_SELF = "rejected: child_run_id '%s' equals this run's " + EV_RUN_ID
MSG_DEPTH = "rejected: child depth %d exceeds " + EV_MAX_DEPTH + " %d"
MSG_BUDGET = "rejected: budget exhausted (" + EV_BUDGET + " %d)"


class SpawnInvalid(Exception):
    """The arguments or the run's lineage are invalid; no record is returned."""


def _lineage_int(task_vars, name):
    """A tfansible_* integer extra var: absent is 0 (the Go zero value that
    exec.Lineage.ExtraVars would have sent); an int or a decimal string is
    accepted (extra vars may arrive templated as strings)."""
    value = task_vars.get(name, 0)
    if isinstance(value, bool):
        raise SpawnInvalid("%s must be a non-negative integer, got %r" % (name, value))
    if isinstance(value, str) and re.fullmatch(r"\d+", value.strip()):
        value = int(value.strip())
    if not isinstance(value, int) or value < 0:
        raise SpawnInvalid("%s must be a non-negative integer, got %r" % (name, value))
    return value


def _run_id(value, what):
    if not isinstance(value, str) or not RUN_ID_RE.match(value):
        raise SpawnInvalid("%s must match %s, got %r" % (what, RUN_ID_RE.pattern, value))
    return value


def plan_spawn(task_vars, child_run_id, playbook, limit=None, extra_vars=None):
    """Check a spawn and return its tfansible_spawn record, accepted
    (status ok, with request) or rejected (status failed, with message).
    Raise SpawnInvalid for invalid input."""
    run_id = task_vars.get(EV_RUN_ID)
    if not isinstance(run_id, str) or not RUN_ID_RE.match(run_id):
        raise SpawnInvalid(
            "this run has no valid %s extra variable (got %r); spawn needs the run "
            "lineage that terraform-provider-ansible passes as tfansible_* extra "
            "variables" % (EV_RUN_ID, run_id)
        )
    # Absent (or empty) means this run is the root. A present one becomes the
    # child's artifact directory name, so it must be a safe run ID too.
    root_run_id = task_vars.get(EV_ROOT_RUN_ID)
    if root_run_id is None or root_run_id == "":
        root_run_id = run_id
    else:
        _run_id(root_run_id, EV_ROOT_RUN_ID)
    depth = _lineage_int(task_vars, EV_DEPTH)
    max_depth = _lineage_int(task_vars, EV_MAX_DEPTH)
    budget = _lineage_int(task_vars, EV_BUDGET)

    _run_id(child_run_id, "child_run_id")
    if not isinstance(playbook, str) or not playbook.strip():
        raise SpawnInvalid("playbook must be a non-empty string")
    if limit is None:
        limit = ""
    if not isinstance(limit, str):
        raise SpawnInvalid("limit must be a string, got %r" % (limit,))
    if extra_vars is None:
        extra_vars = {}
    if not isinstance(extra_vars, dict):
        raise SpawnInvalid("extra_vars must be a dict, got %r" % (extra_vars,))
    reserved = sorted(str(k) for k in extra_vars if str(k).startswith(RESERVED_PREFIX))
    if reserved:
        raise SpawnInvalid(
            "extra_vars may not set %s* keys, got %s" % (RESERVED_PREFIX, ", ".join(reserved))
        )

    child_depth = depth + 1
    record = {
        "child_run_id": child_run_id,
        "playbook": playbook,
        "depth": child_depth,
        "max_depth": max_depth,
        "budget": budget,
    }

    if child_run_id == run_id:
        message = MSG_SELF % child_run_id
    elif max_depth > 0 and child_depth > max_depth:
        message = MSG_DEPTH % (child_depth, max_depth)
    elif budget < 1:
        message = MSG_BUDGET % budget
    else:
        message = None

    if message is not None:
        record.update(status=STATUS_FAILED, message=message)
        return record

    record["status"] = STATUS_OK
    record["request"] = {
        "child_run_id": child_run_id,
        "parent_run_id": run_id,
        "root_run_id": root_run_id,
        "playbook": playbook,
        "limit": limit,
        "extra_vars": dict(extra_vars),
        "depth": child_depth,
        "max_depth": max_depth,
        "budget": budget,
    }
    return record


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
            # task_vars values arrive untemplated: a play or task var such as
            # "{{ item.depth }}" is still the raw string here.
            task_vars = task_vars or {}
            lineage = {
                name: self._templar.template(task_vars[name]) for name in LINEAGE_VARS if name in task_vars
            }
            record = plan_spawn(
                lineage,
                args["child_run_id"],
                args["playbook"],
                args.get("limit"),
                args.get("extra_vars"),
            )
        except SpawnInvalid as e:
            result.update(failed=True, changed=False, msg=str(e))
            return result
        except AnsibleAction as e:
            # Invalid options or arguments (failed), check mode (skipped).
            result.update(e.result)
            return result
        if record["status"] == STATUS_FAILED:
            result.update(failed=True, changed=False, msg=record["message"])
        else:
            result.update(changed=True)
        result[SPAWN_KEY] = record
        return result
