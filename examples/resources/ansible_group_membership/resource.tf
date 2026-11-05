# A database module owns the "db" group's member list without editing the
# ansible_host resources. Membership is additive: hosts that list "db" in
# their own `groups` stay members too.
resource "ansible_group_membership" "db" {
  group = "db"
  hosts = [ansible_host.db1.name, ansible_host.db2.name]
}
