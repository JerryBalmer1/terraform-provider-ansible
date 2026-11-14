# tfansible.harness

Run genealogy for [terraform-provider-ansible](https://github.com/JerryBalmer1/terraform-provider-ansible). The provider embeds this collection (`collections/collections.go`) and installs it into execution environments.

## Contents

- `plugins/action/spawn.py`: the `tfansible.harness.spawn` action plugin. It runs on the controller.
- `plugins/modules/spawn.py`: documentation for `spawn` (`ansible-doc tfansible.harness.spawn`). Running it as a module only fails.
- `meta/runtime.yml`: `requires_ansible`.
- `tests/unit/`: unit tests for the action plugin (pytest or unittest).
- `tests/smoke/spawn.yml`: a playbook that runs `spawn` on localhost and asserts the refusal reasons.
- `tests/sanity/ignore-2.18.txt`: `missing-gplv3-license` for the Apache-2.0 module file.

`cancel_tree` and `lineage_info` are not implemented yet.

## tfansible.harness.spawn

`spawn` checks a child run against the lineage rules in `exec.Lineage` (`internal/exec/target_contract.go`). On success it returns the `tfansible_spawn` record that the provider's ansible-runner lineage plugin records as a spawn.

| Argument | Type | Rule |
|---|---|---|
| `child_run_id` | str, required | Matches `^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$` and differs from `tfansible_run_id`. |
| `playbook` | str, required | Not empty. |
| `budget` | int, required | At least 1 and at most this run's `tfansible_budget`. |

The plugin reads the spawning run's lineage from the `tfansible_run_id`, `tfansible_depth`, `tfansible_max_depth` and `tfansible_budget` extra variables, never from the environment. The task fails when `tfansible_run_id` is missing. An absent integer counts as 0. The child gets depth + 1 and is refused when that exceeds `tfansible_max_depth`. A `tfansible_max_depth` of 0 means unbounded. Check mode skips the task.

The success return is `{"changed": true, "tfansible_spawn": {"child_run_id", "playbook", "depth", "max_depth", "budget"}}`.

**Not implemented:** the provider does not define how a child run is started (on which target, with what inventory and artifacts). Once every rule passes, the task fails with `starting the child run is not implemented` and returns no `tfansible_spawn`. That keeps a spawn that never happened out of the lineage.

## Tests

From the repository root, with the test EE image (`Invoke-Build EEImage`) and Git Bash (`MSYS_NO_PATHCONV=1` keeps the container paths intact):

```sh
C="$(pwd -W)/collections/ansible_collections/tfansible/harness"

# Unit tests (plain unittest; the image has no pytest)
MSYS_NO_PATHCONV=1 docker run --rm -e PYTHONDONTWRITEBYTECODE=1 -e PYTHONPATH=/c \
  -v "$C:/c/ansible_collections/tfansible/harness:ro" -w /tmp --entrypoint python tfansible-test-ee:dev \
  -m unittest -v ansible_collections.tfansible.harness.tests.unit.plugins.action.test_spawn

# Smoke playbook
MSYS_NO_PATHCONV=1 docker run --rm -e PYTHONDONTWRITEBYTECODE=1 -e ANSIBLE_COLLECTIONS_PATH=/c \
  -v "$C:/c/ansible_collections/tfansible/harness:ro" -w /tmp --entrypoint ansible-playbook tfansible-test-ee:dev \
  /c/ansible_collections/tfansible/harness/tests/smoke/spawn.yml

# ansible-test sanity and units. They download their requirements, so they need network access.
# The copy resets the file modes that a Windows bind mount marks executable.
MSYS_NO_PATHCONV=1 docker run --rm -e PYTHONDONTWRITEBYTECODE=1 -v "$C:/src:ro" --entrypoint sh tfansible-test-ee:dev -c '
  mkdir -p /tmp/w/ansible_collections/tfansible && cp -r /src /tmp/w/ansible_collections/tfansible/harness &&
  cd /tmp/w/ansible_collections/tfansible/harness && find . -type f -exec chmod 644 {} + && git init -q . &&
  ansible-test sanity --python 3.12 && ansible-test units --python 3.12 --requirements'
```

The mounts are read-only, so no `__pycache__` or `tests/output` lands in the repository. `collections.go` embeds the whole tree, so `tests/` ships with the collection, as it does in most collections.
