# Run site.yml in a one-shot execution-environment container whenever the
# web server is (re)created. Secrets come from ephemeral values, so they never
# reach the plan or state.

ephemeral "ansible_vault_string" "token" {
  content        = file("${path.module}/token.vault")
  vault_password = var.vault_password
}

ephemeral "ansible_ssh_identity" "deploy" {
  private_key_file = "${path.module}/deploy_ed25519"
}

action "ansible_playbook_run" "site" {
  config {
    content   = ansible_content.site.path
    playbook  = "site.yml"
    inventory = ansible_inventory.lab.rendered
    run_id    = "site"

    target = {
      container = {
        image   = "registry.example.com/ee/base@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
        network = "lab"
      }
    }

    extra_vars = {
      app_version = "1.4.2"
    }
    tags     = ["web"]
    timeouts = { idle = "10m", job = "1h" }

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
