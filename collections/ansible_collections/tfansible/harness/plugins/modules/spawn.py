#!/usr/bin/python
"""Documentation stub for the tfansible.harness.spawn action plugin."""

from __future__ import annotations

DOCUMENTATION = r"""
---
module: spawn
short_description: Spawn a child run under the terraform-provider-ansible run lineage
version_added: 0.1.0
author:
  - JerryBalmer1 (@JerryBalmer1)
description:
  - Checks a child run against the lineage rules of terraform-provider-ansible and
    returns the C(tfansible_spawn) record that the provider's ansible-runner lineage
    plugin records as a spawn of this run.
  - The spawning run's lineage is read from the C(tfansible_run_id), C(tfansible_depth),
    C(tfansible_max_depth) and C(tfansible_budget) extra variables, never from the
    environment. The task fails when C(tfansible_run_id) is not set.
  - The child gets this run's depth + 1 and is refused when that exceeds
    C(tfansible_max_depth). A C(tfansible_max_depth) of 0 (or unset) means unbounded.
  - The child's O(budget) is carved out of this run's C(tfansible_budget). A budget below 1,
    or above this run's budget, is refused.
  - B(Not implemented yet:) starting the child run is not defined by the provider, so
    once every rule passes the task fails with a not-implemented error and returns no
    C(tfansible_spawn) record.
  - Runs on the controller as an action plugin.
options:
  child_run_id:
    description:
      - Run ID of the child run. Must match C(^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$) and differ
        from this run's C(tfansible_run_id).
    type: str
    required: true
  playbook:
    description:
      - Playbook the child run runs. Must be non-empty.
    type: str
    required: true
  budget:
    description:
      - Budget given to the child run, carved out of this run's C(tfansible_budget).
        Must be at least 1 and at most this run's budget.
    type: int
    required: true
attributes:
  check_mode:
    support: none
    description: The task is skipped in check mode.
  diff_mode:
    support: none
    description: No diff is returned.
  platform:
    support: full
    platforms: all
    description: Runs on the controller; no connection to the host is made.
notes:
  - The provider passes the lineage as extra variables; a playbook run outside
    terraform-provider-ansible has none and the task fails.
"""

EXAMPLES = r"""
- name: Spawn a canary child run
  tfansible.harness.spawn:
    child_run_id: "{{ tfansible_run_id }}-canary-1"
    playbook: canary.yml
    budget: 1
"""

RETURN = r"""
tfansible_spawn:
  description:
    - The spawn record the lineage plugin records from this task's C(runner_on_ok) result.
  returned: success
  type: dict
  contains:
    child_run_id:
      description: Run ID of the child run.
      type: str
      returned: success
      sample: r-web-canary-1
    playbook:
      description: Playbook of the child run.
      type: str
      returned: success
      sample: canary.yml
    depth:
      description: Depth of the child run (this run's depth + 1).
      type: int
      returned: success
      sample: 1
    max_depth:
      description: Maximum depth of the run tree (this run's C(tfansible_max_depth); 0 is unbounded).
      type: int
      returned: success
      sample: 3
    budget:
      description: Budget given to the child run.
      type: int
      returned: success
      sample: 1
"""

from ansible.module_utils.basic import AnsibleModule


def main():
    module = AnsibleModule(
        argument_spec={
            "child_run_id": {"type": "str", "required": True},
            "playbook": {"type": "str", "required": True},
            "budget": {"type": "int", "required": True},
        },
        supports_check_mode=False,
    )
    module.fail_json(msg="tfansible.harness.spawn runs as an action plugin on the controller; "
                         "this module file only carries its documentation")


if __name__ == "__main__":
    main()
