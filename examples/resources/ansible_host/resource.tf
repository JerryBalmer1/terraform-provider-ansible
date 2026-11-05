# A Linux host reached over SSH.
resource "ansible_host" "web" {
  name   = "web01"
  groups = ["web"]

  variables = {
    http_port = 8080
    packages  = ["nginx", "certbot"]
  }

  connection_options = {
    type = "ssh"
    host = "10.0.0.11"
    user = "deploy"
  }
}

# A Windows host. With windows = true and no type, psrp is used
# (preference order psrp > ssh > winrm).
resource "ansible_host" "win" {
  name   = "win01"
  groups = ["windows"]

  connection_options = {
    windows         = true
    host            = "10.0.0.21"
    port            = 5986
    protocol        = "https"
    cert_validation = "ignore"
    auth            = "ntlm"
    user            = "Administrator"
  }

  # No secrets here: hosts are stored in state. The password goes to the run,
  # for example host_secrets = { win01 = { ansible_password = var.windows_admin_password } }
  # on action "ansible_playbook_run".
}
