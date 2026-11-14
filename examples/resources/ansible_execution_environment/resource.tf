data "ansible_requirements" "ee" {
  collection {
    name    = "ansible.windows"
    version = "==3.2.0"
  }
  python_package {
    requirement = "pypsrp[kerberos,credssp]==0.8.1"
  }
  system_package {
    name     = "krb5-workstation"
    profiles = ["platform:rpm"]
  }
  powershell_module {
    name    = "Pester"
    version = "[5.0.0,6.0.0)"
  }
}

resource "ansible_execution_environment" "base" {
  base_image     = "registry.access.redhat.com/ubi9/ubi:9.6"
  ansible_core   = "ansible-core==2.18.6"
  ansible_runner = "ansible-runner==2.4.1"

  # UBI 9's default python3 is 3.9; current ansible-core needs a newer one.
  python_interpreter = {
    package_system = "python3.12"
    python_path    = "/usr/bin/python3.12"
  }

  # The data source's outputs map onto requirements directly.
  requirements = data.ansible_requirements.ee

  powershell = {
    modules_json = data.ansible_requirements.ee.powershell_modules_json
  }

  include_lineage_plugin = true
  include_receptor       = true

  additional_build_steps = {
    append_final = ["RUN $PKGMGR install -y openssh-clients && $PKGMGR clean all"]
  }
}

# The Docker provider builds the image from the rendered context.
resource "docker_image" "ee" {
  name = "registry.example.com/ansible/ee:${substr(ansible_execution_environment.base.context_sha256, 0, 12)}"
  build {
    context    = ansible_execution_environment.base.context_path
    dockerfile = "Containerfile"
  }
  triggers = {
    context = ansible_execution_environment.base.context_sha256
  }
}
