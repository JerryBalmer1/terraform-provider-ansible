# Load (and decrypt) an SSH key in memory for a run's write-only
# ssh_private_key. The key never reaches plan or state.
ephemeral "ansible_ssh_identity" "deploy" {
  private_key_file = pathexpand("~/.ssh/id_ed25519")
  passphrase       = var.ssh_key_passphrase
}

variable "ssh_key_passphrase" {
  type      = string
  sensitive = true
  ephemeral = true
  default   = null
}

# private_key_openssh is the unencrypted key; public_key and
# fingerprint_sha256 are handy for authorized_keys and known_hosts tooling.
