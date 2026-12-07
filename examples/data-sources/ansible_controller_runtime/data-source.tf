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

# Ask the engine itself whether it has the execution environment image and,
# if not, whether it can reach the image's registry. A registry published on
# the host's 127.0.0.1 is often unreachable for the engine (on Docker Desktop
# the engine connects from a VM); then reason explains why and prints the fix.
data "ansible_controller_runtime" "ee" {
  execution_target = "container"
  image            = "registry.example.com/ee/base:1"
}

output "ee_image_present" {
  value = data.ansible_controller_runtime.ee.image_present
}

output "ee_registry_reachable" {
  value = data.ansible_controller_runtime.ee.registry_reachable
}

output "ee_reason" {
  value = data.ansible_controller_runtime.ee.reason
}
