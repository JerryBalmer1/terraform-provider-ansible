# Run site.yml in a one-shot execution-environment container whenever the
# web server is (re)created. Secrets come from ephemeral values, so they never
# reach the plan or state.

ephemeral "ansible_vault_string" "token" {
  content        = file("${path.module}/token.vault")
  vault_password = var.vault_password
}

# Registry password for the EE image, kept in a vault file in the repo.
ephemeral "ansible_vault_string" "registry_password" {
  content        = file("${path.module}/registry-password.vault")
  vault_password = var.vault_password
}

ephemeral "ansible_ssh_identity" "deploy" {
  private_key_file = "${path.module}/deploy_ed25519"
}

variable "env" {
  type    = string
  default = "lab"
}

# run_id is required and must be computable again on the next plan, where
# data "ansible_run" reads the run. random_id keeps its value in state and
# gets a new one whenever the keeper changes, so every trigger is a new,
# addressable run and older runs stay on disk. (timestamp() would change on
# every plan, so nothing could ever read the run back.)
resource "random_id" "site_run" {
  byte_length = 4
  keepers = {
    web = docker_container.web.id
  }
}

action "ansible_playbook_run" "site" {
  config {
    content   = ansible_content.site.path
    playbook  = "site.yml"
    inventory = ansible_inventory.lab.rendered
    run_id    = "${var.env}-site-${random_id.site_run.hex}"

    target = {
      container = {
        image   = "registry.example.com/ee/base@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
        network = "lab"

        # Only used when the engine has to pull the image. Write-only: the
        # password comes from an ephemeral value, never from state or the plan.
        registry_auth = {
          server_address = "registry.example.com"
          username       = "ci-puller"
          password       = ephemeral.ansible_vault_string.registry_password.plaintext
        }
      }
    }

    extra_vars = {
      app_version = "1.4.2"
    }
    tags     = ["web"]
    timeouts = { idle = "10m", job = "1h" }

    # Spawn limits for runs started with tfansible.harness.spawn (defaults 3 and 10).
    max_depth = 2
    budget    = 5

    # Write-only: pass ephemeral values (a literal would be stored in the saved plan file).
    ssh_private_key   = ephemeral.ansible_ssh_identity.deploy.private_key_openssh
    become_password   = var.become_password
    secret_extra_vars = { api_token = ephemeral.ansible_vault_string.token.plaintext }
  }
}

resource "terraform_data" "web" {
  input = docker_container.web.id

  lifecycle {
    action_trigger {
      events  = [after_create, after_update]
      actions = [action.ansible_playbook_run.site]
    }
  }
}
