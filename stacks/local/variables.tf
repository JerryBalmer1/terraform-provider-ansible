variable "docker_host" {
  description = "Docker Engine endpoint for both providers, e.g. npipe:////./pipe/docker_engine or tcp://host:2376. null uses DOCKER_HOST, then the platform default."
  type        = string
  default     = null
}

variable "name_prefix" {
  description = "Prefix for the network, container and image names this stack creates."
  type        = string
  default     = "tfansible-local"
}

variable "image_repository" {
  description = "Repository the built images are tagged into (local only; nothing is pushed)."
  type        = string
  default     = "localhost/tfansible"
}

variable "network_name" {
  description = "Docker network shared by the target containers and the execution-environment worker."
  type        = string
  default     = "tfansible-local"
}

variable "ee_base_image" {
  description = "RPM-based base image for the execution environment, with a tag or digest."
  type        = string
  default     = "registry.access.redhat.com/ubi9/ubi:9.6"
}

variable "ansible_core" {
  description = "pip requirement for ansible-core in the execution environment."
  type        = string
  default     = "ansible-core==2.18.6"
}

variable "ansible_runner" {
  description = "pip requirement for ansible-runner in the execution environment (the provider needs 2.4.x)."
  type        = string
  default     = "ansible-runner==2.4.1"
}

variable "target_base_image" {
  description = "Debian/Ubuntu base image for the target containers (built from target/Dockerfile with sshd and python3)."
  type        = string
  default     = "ubuntu:24.04"
}

variable "nodes" {
  description = "Target containers to create, keyed by inventory host name."
  type = map(object({
    groups = optional(list(string), [])
  }))
  default = {
    node1 = { groups = ["web"] }
    node2 = { groups = ["web"] }
    node3 = { groups = ["db"] }
  }
}

variable "ssh_user" {
  description = "User the playbook connects as on the targets."
  type        = string
  default     = "ansible"
}

variable "ssh_public_key" {
  description = "authorized_keys line installed for ssh_user on every target. Not secret. Without it the containers start but the run cannot log in."
  type        = string
  default     = ""
  nullable    = false
}

variable "ssh_private_key" {
  description = "Private key (OpenSSH or PEM) matching ssh_public_key. Ephemeral: passed only to the action's write-only ssh_private_key, never stored in state or the plan."
  type        = string
  default     = null
  sensitive   = true
  ephemeral   = true
}
