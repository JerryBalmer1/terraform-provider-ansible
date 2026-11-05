# Decrypt a vault file in memory; nothing reaches plan or state.
ephemeral "ansible_vault" "db" {
  vault_file     = "${path.module}/group_vars/db/vault.yml"
  vault_password = var.vault_password
}

variable "vault_password" {
  type      = string
  sensitive = true
  ephemeral = true
}

# `data` is the content parsed as YAML; `yaml` is the raw text.
locals {
  db_password = ephemeral.ansible_vault.db.data.db_password
}
