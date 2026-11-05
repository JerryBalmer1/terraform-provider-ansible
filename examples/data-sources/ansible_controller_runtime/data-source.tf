# Fail the plan early when this controller cannot run playbooks in
# containers (no reachable Docker Engine, or an engine in Windows-containers
# mode).
data "ansible_controller_runtime" "this" {
  execution_target = "container"
  require_valid    = true
}

output "docker_engine" {
  value = data.ansible_controller_runtime.this.engine_version
}
