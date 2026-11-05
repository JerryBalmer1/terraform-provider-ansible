resource "ansible_inventory" "site" {
  name = "site"

  # Whole resources fit: hosts take ansible_host objects (or plain names),
  # groups take ansible_group objects, memberships take
  # ansible_group_membership objects.
  hosts             = [ansible_host.web, ansible_host.win]
  groups            = [ansible_group.prod]
  group_memberships = [ansible_group_membership.db]

  # Variables for group "all".
  variables = {
    ansible_python_interpreter = "auto_silent"
  }

  # Static INI or YAML inventories merged first.
  sources = [
    { path = "${path.module}/legacy-hosts.ini" },
    {
      content = <<-EOT
        [monitoring]
        prom[01:02].example.com
      EOT
    },
  ]
}

# `rendered` is the YAML inventory text a run consumes; content_sha256 makes a
# good trigger.
output "inventory_sha" {
  value = ansible_inventory.site.content_sha256
}
