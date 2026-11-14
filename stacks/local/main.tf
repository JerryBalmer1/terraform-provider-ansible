# Local end-to-end stack: build an execution environment (EE) image, start target
# containers on a private network, and run playbooks/site.yml against them from a
# one-shot EE worker container. Everything goes through the Docker Engine API.

locals {
  # Every group any node names, for ansible_group.
  groups = toset(flatten([for n in values(var.nodes) : n.groups]))
}

# --- Galaxy content baked into the EE ------------------------------------------

data "ansible_requirements" "ee" {
  collection {
    name    = "ansible.windows"
    version = "==3.2.0"
  }
  collection {
    name    = "community.general"
    version = "==10.7.0"
  }
  role {
    src     = "geerlingguy.java"
    version = "2.4.0"
  }
}

check "requirements_pinned" {
  assert {
    condition     = length(data.ansible_requirements.ee.unpinned) == 0
    error_message = "Unpinned requirements: ${join(", ", data.ansible_requirements.ee.unpinned)}"
  }
}

check "ssh_key_set" {
  assert {
    condition     = var.ssh_public_key != ""
    error_message = "ssh_public_key is empty: the targets will start, but the playbook run cannot log in. Set TF_VAR_ssh_public_key and TF_VAR_ssh_private_key."
  }
}

# --- Execution environment image ----------------------------------------------

resource "ansible_execution_environment" "ee" {
  base_image     = var.ee_base_image
  ansible_core   = var.ansible_core
  ansible_runner = var.ansible_runner

  # UBI 9's default python3 is 3.9; current ansible-core needs a newer one.
  python_interpreter = {
    package_system = "python3.12"
    python_path    = "/usr/bin/python3.12"
  }

  requirements = data.ansible_requirements.ee

  include_lineage_plugin = true

  # The worker reaches the targets over SSH.
  additional_build_steps = {
    append_final = ["RUN $PKGMGR install -y openssh-clients && $PKGMGR clean all"]
  }
}

resource "docker_image" "ee" {
  name = "${var.image_repository}/ee:${substr(ansible_execution_environment.ee.context_sha256, 0, 12)}"
  build {
    context    = ansible_execution_environment.ee.context_path
    dockerfile = "Containerfile"
  }
  triggers = {
    context = ansible_execution_environment.ee.context_sha256
  }
}

# --- Targets ------------------------------------------------------------------

resource "docker_image" "target" {
  name = "${var.image_repository}/target:local"
  build {
    context = "${path.module}/target"
    args = {
      BASE_IMAGE = var.target_base_image
      SSH_USER   = var.ssh_user
    }
  }
}

resource "docker_network" "lab" {
  name = var.network_name
}

resource "docker_container" "node" {
  for_each = var.nodes

  name     = "${var.name_prefix}-${each.key}"
  hostname = each.key
  image    = docker_image.target.name

  env = {
    AUTHORIZED_KEYS = var.ssh_public_key
  }

  networks = {
    (docker_network.lab.name) = {
      aliases = [each.key]
    }
  }
}

# --- Inventory ----------------------------------------------------------------

resource "ansible_host" "node" {
  for_each = var.nodes

  name   = each.key
  groups = each.value.groups

  connection_options = {
    type = "ssh"
    # The container name resolves on the shared network the worker joins.
    host = docker_container.node[each.key].name
    user = var.ssh_user
  }
}

resource "ansible_group" "group" {
  for_each = local.groups

  name = each.key
}

resource "ansible_inventory" "lab" {
  name   = "local"
  hosts  = [for h in values(ansible_host.node) : h]
  groups = [for g in values(ansible_group.group) : g]
  variables = {
    ansible_python_interpreter = "/usr/bin/python3"
  }
}

# --- Playbook run -------------------------------------------------------------

resource "ansible_content" "site" {
  source {
    type = "local"
    uri  = "${path.module}/playbooks"
  }
}

locals {
  # A new run id whenever the set of target containers changes, so each run is
  # addressable and the next plan can compute the same id again.
  run_id = "local-site-${substr(sha256(join(",", sort([for c in values(docker_container.node) : c.id]))), 0, 12)}"
}

action "ansible_playbook_run" "site" {
  config {
    content   = ansible_content.site.path
    playbook  = "site.yml"
    inventory = ansible_inventory.lab.rendered
    run_id    = local.run_id

    target = {
      container = {
        image       = docker_image.ee.id
        engine_host = var.docker_host
        network     = docker_network.lab.name
      }
    }

    extra_vars = {
      stack = "local"
    }
    timeouts = { idle = "10m", job = "30m" }

    # Write-only, from an ephemeral variable.
    ssh_private_key = var.ssh_private_key
  }
}

resource "terraform_data" "targets" {
  input = {
    containers = [for c in values(docker_container.node) : c.id]
    inventory  = ansible_inventory.lab.content_sha256
    content    = ansible_content.site.digest
  }

  lifecycle {
    action_trigger {
      events  = [after_create, after_update]
      actions = [action.ansible_playbook_run.site]
    }
  }
}
