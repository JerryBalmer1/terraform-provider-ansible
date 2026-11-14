terraform {
  # 1.16.0 adds destroy-time action triggers, on_failure and dependency-ordered actions.
  required_version = ">= 1.16.0"

  # Both providers are served from local builds through dev_overrides in dev.tfrc.
  # Terraform does not check version constraints for overridden providers, so none are set.
  required_providers {
    ansible = {
      source = "JerryBalmer1/ansible"
    }
    docker = {
      source = "JerryBalmer1/docker"
    }
  }
}

provider "docker" {
  # null falls through to DOCKER_HOST, the Docker CLI context, then the platform default.
  host = var.docker_host
}

# Execution targets are chosen per run on the action; the provider has no arguments.
provider "ansible" {}
