data "ansible_requirements" "windows" {
  collection {
    name    = "ansible.windows"
    version = "==3.2.0"
  }
  collection {
    name    = "community.general"
    version = ">=10.0.0,<11.0.0"
  }
  role {
    src     = "geerlingguy.java"
    version = "2.4.0"
  }

  python_package {
    requirement = "pypsrp[kerberos,credssp]==0.8.1"
  }
  python_package {
    requirement = "pywinrm==0.5.0"
  }

  system_package {
    name     = "krb5-workstation"
    profiles = ["platform:rpm"]
  }
  system_package {
    name     = "gcc"
    profiles = ["platform:rpm", "compile"]
  }

  powershell_module {
    name    = "Pester"
    version = "[5.0.0,6.0.0)"
  }

  galaxy_server {
    id  = "galaxy"
    url = "https://galaxy.ansible.com/api/"
  }
}

# Fail early when something is not pinned exactly.
check "requirements_pinned" {
  assert {
    condition     = length(data.ansible_requirements.windows.unpinned) == 0
    error_message = "Unpinned requirements: ${join(", ", data.ansible_requirements.windows.unpinned)}"
  }
}

output "requirements_yml" {
  value = data.ansible_requirements.windows.requirements_yml
}
