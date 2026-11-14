output "ee_image" {
  description = "Tag of the built execution-environment image."
  value       = docker_image.ee.name
}

output "requirements_yml" {
  description = "Galaxy requirements baked into the EE."
  value       = data.ansible_requirements.ee.requirements_yml
}

output "nodes" {
  description = "Target container name per inventory host."
  value       = { for k, c in docker_container.node : k => c.name }
}

output "inventory" {
  description = "Rendered inventory passed to the run."
  value       = ansible_inventory.lab.rendered
}

output "run_id" {
  description = "Run id of the playbook run for the current set of targets; read it back with data \"ansible_run\"."
  value       = local.run_id
}
