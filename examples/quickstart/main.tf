# Quickstart: build an execution environment (EE) image, start one SSH target
# container, and run playbooks/site.yml against it from a one-shot EE worker
# container. Everything goes through the Docker Engine API (DOCKER_HOST, else
# the platform default for both providers).

terraform {
  # 1.16.0 adds destroy-time action triggers, on_failure and dependency-ordered actions.
  required_version = ">= 1.16.0"

  required_providers {
    ansible = {
      source  = "JerryBalmer1/ansible"
      version = "~> 0.1"
    }
    docker = {
      source  = "kreuzwerker/docker"
      version = "~> 4.7"
    }
  }
}

provider "ansible" {}
provider "docker" {}

variable "ssh_public_key" {
  description = "authorized_keys line for the target's ansible user. Not secret."
  type        = string
}

variable "ssh_private_key" {
  description = "Private key matching ssh_public_key. Ephemeral: it reaches only the action's write-only ssh_private_key, never state or the plan."
  type        = string
  sensitive   = true
  ephemeral   = true
}

# --- Execution environment ----------------------------------------------------

resource "ansible_execution_environment" "ee" {
  base_image     = "registry.access.redhat.com/ubi9/ubi:9.6"
  ansible_core   = "ansible-core==2.18.6"
  ansible_runner = "ansible-runner==2.4.1"

  # UBI 9's default python3 is 3.9; current ansible-core needs a newer one.
  python_interpreter = {
    package_system = "python3.12"
    python_path    = "/usr/bin/python3.12"
  }

  # Lets data "ansible_run" read the run's lineage record.
  include_lineage_plugin = true

  # The worker reaches the target over SSH.
  additional_build_steps = {
    append_final = ["RUN $PKGMGR install -y openssh-clients && $PKGMGR clean all"]
  }
}

resource "docker_image" "ee" {
  name = "localhost/tfansible-quickstart/ee:${substr(ansible_execution_environment.ee.context_sha256, 0, 12)}"
  build {
    context    = ansible_execution_environment.ee.context_path
    dockerfile = "Containerfile"
  }
  triggers = {
    context = ansible_execution_environment.ee.context_sha256
  }
}

# --- Target -------------------------------------------------------------------

resource "docker_image" "target" {
  name = "localhost/tfansible-quickstart/target:latest"
  build {
    context = "${path.module}/target"
  }
  triggers = {
    dockerfile = filesha256("${path.module}/target/Dockerfile")
    entrypoint = filesha256("${path.module}/target/entrypoint.sh")
  }
}

resource "docker_network" "lab" {
  name = "tfansible-quickstart"
}

resource "docker_container" "target" {
  name     = "tfansible-quickstart-node1"
  hostname = "node1"
  image    = docker_image.target.image_id
  env      = ["AUTHORIZED_KEYS=${var.ssh_public_key}"]

  networks_advanced {
    name = docker_network.lab.name
  }
}

# --- Inventory ----------------------------------------------------------------

resource "ansible_host" "node1" {
  name = "node1"

  connection_options = {
    type = "ssh"
    # The container name resolves on the network the worker joins.
    host = docker_container.target.name
    user = "ansible"
  }
}

resource "ansible_inventory" "lab" {
  name  = "quickstart"
  hosts = [ansible_host.node1]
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
  # Kept in state through the container id, so the next plan computes the same
  # id and data "ansible_run" can read the run back. A new container is a new run.
  run_id = "quickstart-${substr(docker_container.target.id, 0, 12)}"
}

action "ansible_playbook_run" "site" {
  config {
    content   = ansible_content.site.path
    playbook  = "site.yml"
    inventory = ansible_inventory.lab.rendered
    run_id    = local.run_id

    target = {
      container = {
        image   = docker_image.ee.image_id
        network = docker_network.lab.name
      }
    }

    timeouts = { idle = "5m", job = "15m" }

    # Write-only, from an ephemeral variable.
    ssh_private_key = var.ssh_private_key
  }
}

# Runs the playbook after the target is created, and again when it, the
# inventory or the playbooks change.
resource "terraform_data" "site" {
  input = {
    target    = docker_container.target.id
    inventory = ansible_inventory.lab.content_sha256
    content   = ansible_content.site.digest
  }

  lifecycle {
    action_trigger {
      events  = [after_create, after_update]
      actions = [action.ansible_playbook_run.site]
    }
  }
}

# --- Results ------------------------------------------------------------------

# Data sources read at plan time, before actions run, so this shows the run
# from the previous apply (found = false until then).
data "ansible_run" "site" {
  run_id = local.run_id
}

output "run_id" {
  value = local.run_id
}

output "run_status" {
  value = data.ansible_run.site.found ? data.ansible_run.site.status : "not run yet"
}

output "event_stream" {
  description = "Path of the run's events.jsonl (sdk/event envelopes, one per line)."
  value       = data.ansible_run.site.event_stream
}
