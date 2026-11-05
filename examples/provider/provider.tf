terraform {
  # 1.16.0 adds destroy-time action triggers, on_failure and dependency-ordered actions.
  required_version = ">= 1.16.0"

  required_providers {
    ansible = {
      source = "JerryBalmer1/ansible"
    }
  }
}

# The provider block has no arguments yet. Execution targets (container, receptor, local)
# are chosen per run on the ansible_playbook_run action.
provider "ansible" {}
