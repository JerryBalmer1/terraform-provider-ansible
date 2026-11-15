#!/usr/bin/python
"""Documentation stub for the tfansible.harness.spawn action plugin."""

from __future__ import annotations

DOCUMENTATION = r"""
---
module: spawn
short_description: Request a child run under the terraform-provider-ansible run lineage
version_added: 0.1.0
author:
  - JerryBalmer1 (@JerryBalmer1)
description:
  - Checks a child run against the lineage rules of terraform-provider-ansible and
    returns a spawn request in the C(tfansible_spawn) record. The task never starts a run;
    the provider starts accepted children after the spawning run finishes.
  - The spawning run's lineage is read from the C(tfansible_run_id), C(tfansible_root_run_id),
    C(tfansible_depth), C(tfansible_max_depth) and C(tfansible_budget) extra variables, never
    from the environment. An absent integer counts as 0; an absent C(tfansible_root_run_id)
    means this run is the root.
  - "The rules, first failure wins: a O(child_run_id) equal to C(tfansible_run_id) is rejected;
    the child gets this run's depth + 1 and is rejected when that exceeds C(tfansible_max_depth)
    (0 is unbounded); a C(tfansible_budget) below 1 is rejected."
  - C(tfansible_budget) is what the whole run tree has left. The provider holds it per root run
    and takes one off for every child it starts.
  - A rejected spawn fails and still returns a C(tfansible_spawn) record with C(status=failed)
    and a C(message) equal to C(msg). Invalid input (no valid C(tfansible_run_id), a malformed
    O(child_run_id), an empty O(playbook), a C(tfansible_) key in O(extra_vars), or a lineage
    integer that is not a non-negative integer) fails without a record.
  - Runs on the controller as an action plugin.
options:
  child_run_id:
    description:
      - Run ID of the child run. Must match C(^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$), differ
        from this run's C(tfansible_run_id) and be unique within the run tree.
    type: str
    required: true
  playbook:
    description:
      - Playbook the child run runs, relative to the spawning run's content directory.
        Must be non-empty.
    type: str
    required: true
  limit:
    description:
      - Inventory limit for the child run. Empty or absent, the child keeps the spawning
        run's limit.
    type: str
  extra_vars:
    description:
      - Extra variables for the child run, merged over the spawning run's extra variables
        (shallow; these win). Keys starting with C(tfansible_) are invalid.
    type: dict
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
    terraform-provider-ansible has no C(tfansible_run_id) and the task fails.
"""

EXAMPLES = r"""
- name: Request a canary child run
  tfansible.harness.spawn:
    child_run_id: "{{ tfansible_run_id }}-canary-1"
    playbook: canary.yml
    limit: web1
    extra_vars:
      canary: true
"""

RETURN = r"""
tfansible_spawn:
  description:
    - The spawn record. The lineage plugin records it from C(runner_on_ok) (accepted) or
      C(runner_on_failed) (rejected).
  returned: success or when the spawn is rejected
  type: dict
  contains:
    child_run_id:
      description: Run ID of the child run.
      type: str
      returned: always
      sample: r-web-canary-1
    playbook:
      description: Playbook of the child run.
      type: str
      returned: always
      sample: canary.yml
    depth:
      description: Depth of the child run (this run's C(tfansible_depth) + 1).
      type: int
      returned: always
      sample: 1
    max_depth:
      description: Maximum depth of the run tree (this run's C(tfansible_max_depth); 0 is unbounded).
      type: int
      returned: always
      sample: 3
    budget:
      description: The C(tfansible_budget) the spawn was checked against.
      type: int
      returned: always
      sample: 10
    status:
      description: C(ok) for an accepted spawn, C(failed) for a rejected one.
      type: str
      returned: always
      sample: ok
    message:
      description: "Why the spawn was rejected; equals C(msg) and starts with C(rejected: )."
      type: str
      returned: when the spawn is rejected
      sample: "rejected: budget exhausted (tfansible_budget 0)"
    request:
      description: What the provider needs to start the child run.
      type: dict
      returned: success
      contains:
        child_run_id:
          description: Run ID of the child run.
          type: str
          returned: success
          sample: r-web-canary-1
        parent_run_id:
          description: This run's C(tfansible_run_id).
          type: str
          returned: success
          sample: r-web
        root_run_id:
          description: This run's C(tfansible_root_run_id), or C(tfansible_run_id) for a root run.
          type: str
          returned: success
          sample: r-web
        playbook:
          description: Playbook of the child run.
          type: str
          returned: success
          sample: canary.yml
        limit:
          description: Inventory limit for the child run; empty keeps the spawning run's limit.
          type: str
          returned: success
          sample: ""
        extra_vars:
          description: Extra variables merged over the spawning run's; empty when not given.
          type: dict
          returned: success
          sample: {}
        depth:
          description: Depth of the child run.
          type: int
          returned: success
          sample: 1
        max_depth:
          description: Maximum depth of the run tree (0 is unbounded).
          type: int
          returned: success
          sample: 3
        budget:
          description: The C(tfansible_budget) the spawn was checked against.
          type: int
          returned: success
          sample: 10
"""

from ansible.module_utils.basic import AnsibleModule


def main():
    module = AnsibleModule(
        argument_spec={
            "child_run_id": {"type": "str", "required": True},
            "playbook": {"type": "str", "required": True},
            "limit": {"type": "str"},
            "extra_vars": {"type": "dict"},
        },
        supports_check_mode=False,
    )
    module.fail_json(msg="tfansible.harness.spawn runs as an action plugin on the controller; "
                         "this module file only carries its documentation")


if __name__ == "__main__":
    main()
