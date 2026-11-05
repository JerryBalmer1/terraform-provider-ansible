resource "ansible_group" "prod" {
  name     = "prod"
  children = ["web", "db"]

  variables = {
    env      = "prod"
    ntp_pool = ["0.pool.ntp.org", "1.pool.ntp.org"]
  }
}
