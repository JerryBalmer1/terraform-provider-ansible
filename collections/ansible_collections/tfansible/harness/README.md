# tfansible.harness

Run genealogy for [terraform-provider-ansible](https://github.com/JerryBalmer1/terraform-provider-ansible). The provider embeds this collection (`collections/collections.go`) and installs it into execution environments.

## Contents

- `plugins/action/spawn.py`: the `tfansible.harness.spawn` action plugin. It runs on the controller.
- `plugins/modules/spawn.py`: documentation for `spawn` (`ansible-doc tfansible.harness.spawn`). Running it as a module only fails.
- `meta/runtime.yml`: `requires_ansible`.
- `tests/unit/`: unit tests for the action plugin (pytest or unittest).
- `tests/smoke/spawn.yml`: a playbook that runs `spawn` on localhost and asserts the request and the rejection reasons.
- `tests/sanity/ignore-2.18.txt`: `missing-gplv3-license` for the Apache-2.0 module file.

`cancel_tree` and `lineage_info` are not implemented yet.

## tfansible.harness.spawn

`spawn` never starts a run. It checks a spawn against the run's lineage and returns a spawn **request**; the provider (`internal/provider/spawn_exec.go`) starts the child after the spawning run finishes. The execution environment has no Docker socket and needs none.

| Argument | Type | Rule |
|---|---|---|
| `child_run_id` | str, required | Matches `^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`. Unique within the run tree. |
| `playbook` | str, required | Not empty. Relative to the spawning run's content directory. |
| `limit` | str, optional | Inventory limit for the child. Empty or absent: the child keeps the spawning run's limit. |
| `extra_vars` | dict, optional | Merged over the spawning run's `extra_vars` (shallow; the request wins). Keys starting with `tfansible_` are invalid. |

The plugin reads the spawning run's lineage from the `tfansible_run_id`, `tfansible_root_run_id`, `tfansible_depth`, `tfansible_max_depth` and `tfansible_budget` extra variables, never from the environment. An absent integer counts as 0; an absent `tfansible_root_run_id` means this run is the root. Check mode skips the task.

### Lineage rules

- **Budget** is a running total per root run: the most descendant runs the whole tree may start. The provider holds the remaining count, takes one off for every child it starts, and passes what is left to each run as `tfansible_budget`. `spawn` rejects when `tfansible_budget` is below 1.
- **Depth**: the child gets depth + 1 and is rejected when that exceeds `tfansible_max_depth`. A `tfansible_max_depth` of 0 means unbounded.
- **Self-spawn**: a `child_run_id` equal to `tfansible_run_id` is rejected.

The Terraform action `ansible_playbook_run`'s `budget` (default 10) and `max_depth` (default 3) arguments set the root run's values; `spawn` itself has no `budget` argument.

### Contract: the `tfansible_spawn` result

This section is the contract between the collection, the lineage plugin (`internal/lineage/plugin/`), the live event mapper (`internal/runner/events/envelope.go`), the Go lineage reader (`internal/lineage/sdk.go`) and the spawn executor.

**Accepted.** The task returns `changed: true` and:

```json
{
  "tfansible_spawn": {
    "child_run_id": "r-web-canary-1",
    "playbook": "canary.yml",
    "depth": 1,
    "max_depth": 3,
    "budget": 10,
    "status": "ok",
    "request": {
      "child_run_id": "r-web-canary-1",
      "parent_run_id": "r-web",
      "root_run_id": "r-web",
      "playbook": "canary.yml",
      "limit": "",
      "extra_vars": {},
      "depth": 1,
      "max_depth": 3,
      "budget": 10
    }
  }
}
```

| Field | Meaning |
|---|---|
| `child_run_id`, `playbook` | From the arguments. |
| `depth` | The child's depth: `tfansible_depth` + 1. |
| `max_depth` | `tfansible_max_depth` (0 is unbounded). |
| `budget` | The `tfansible_budget` the spawn was checked against: what the tree had left when this run started. |
| `status` | `ok`. |
| `request` | What the provider needs to start the child. `parent_run_id` is `tfansible_run_id`; `root_run_id` is `tfansible_root_run_id`, or `tfansible_run_id` for a root. `limit` is `""` and `extra_vars` is `{}` when not given. `depth`, `max_depth` and `budget` repeat the fields above. |

**Rejected** (budget exhausted, too deep, self-spawn). The task fails and still returns a record, so the rejection appears as a failed spawn node in both the lineage and the live event stream:

```json
{
  "failed": true,
  "changed": false,
  "msg": "rejected: budget exhausted (tfansible_budget 0)",
  "tfansible_spawn": {
    "child_run_id": "r-web-canary-1",
    "playbook": "canary.yml",
    "depth": 1,
    "max_depth": 3,
    "budget": 0,
    "status": "failed",
    "message": "rejected: budget exhausted (tfansible_budget 0)"
  }
}
```

A rejected record has no `request`. `message` equals `msg` and always starts with `rejected: `. The reasons are:

| Rule | `message` |
|---|---|
| Budget | `rejected: budget exhausted (tfansible_budget <n>)` |
| Depth | `rejected: child depth <d> exceeds tfansible_max_depth <m>` |
| Self-spawn | `rejected: child_run_id '<id>' equals this run's tfansible_run_id` |

When more than one rule fails, the first in this order wins: self-spawn, depth, budget.

**Invalid** input fails the task **without** a `tfansible_spawn` record, because there's no safe node id to record it under. Invalid input is a missing or malformed `tfansible_run_id`, a non-empty `tfansible_root_run_id` that doesn't match the run id pattern (an empty one means this run is the root), a `child_run_id` that doesn't match the pattern, an empty `playbook`, a non-string `limit`, a non-dict `extra_vars` or a `tfansible_` key, or a lineage integer that is not a non-negative integer. The plugin templates the `tfansible_*` lineage variables before it checks them.

**Consumers:**

- The lineage plugin records every record, accepted or rejected, from `runner_on_ok` and `runner_on_failed`, including looped `results`. It writes them in `lineage.json` `spawns` with `status`, `message` and `request` as given. Only accepted (`status` `ok`) child ids go into `children`.
- The live mapper emits one spawn envelope per record. An accepted record gets status `ok`; a rejected one gets status `failed`, with `message` in the spawn payload.
- The provider's spawn executor starts accepted requests breadth-first, one at a time, after the spawning run finishes. It checks the budget, depth and child id uniqueness again. A request it can't start (budget used up by siblings, for example) is rejected after the fact with `rejected: budget exhausted (root run <root> has no budget left)` or a similar reason. The executor sets that record in the spawning run's `lineage.json` to `status: failed` with the `message`, drops it from `children`, and appends a failed spawn envelope with the same `node_id` to that run's `events.jsonl`. Both trees still match.
- A child uses the spawning run's target kind, image, inventory, content directory and secrets. `request.playbook` replaces the playbook, a non-empty `request.limit` replaces the limit, and `request.extra_vars` is merged over the extra vars. Its artifacts are `<artifacts_dir>/<root_run_id>/<child_run_id>/` for every descendant, with its own `events.jsonl`, and it gets `tfansible_budget` = what the tree has left after its own start.

## Tests

From the repository root, with the test EE image (`Invoke-Build EEImage` or `make eeimage`), `Invoke-Build Harness` (PowerShell) or `make harness` runs the unit tests and the smoke playbook below against the mounted source, not the copy baked into the image. Both take the image tag (`-EEImageTag` / `EE_IMAGE_TAG`, default `tfansible-test-ee:dev`) and skip ansible-test.

The same commands by hand, from Git Bash (`MSYS_NO_PATHCONV=1` keeps the container paths intact):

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
