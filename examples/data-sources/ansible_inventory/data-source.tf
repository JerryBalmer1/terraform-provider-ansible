# Parse an existing static inventory (INI or YAML) into structured values.
data "ansible_inventory" "legacy" {
  source = "${path.module}/hosts.ini"
}

# Bring every parsed host under Terraform management.
resource "ansible_host" "imported" {
  for_each  = data.ansible_inventory.legacy.hosts
  name      = each.key
  groups    = each.value.groups
  variables = each.value.variables
}

# The ansible/ansible v1.5.0 block form also works; `json` keeps its shape.
data "ansible_inventory" "blocks" {
  group {
    name = "web"
    vars = { tier = "frontend" }

    host {
      name         = "web01"
      ansible_host = "10.0.0.11"
      ansible_user = "deploy"
    }
  }
}
