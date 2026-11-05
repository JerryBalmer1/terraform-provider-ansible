# A project checked out from a repository at a tag; resolved_ref records the
# commit.
resource "ansible_content" "site" {
  source {
    type = "git"
    uri  = "https://github.com/example/ansible-site.git"
    ref  = "v1.4.0"
  }
}

# A directory next to the configuration. Plan re-reads it and plans an
# update when a file changes.
resource "ansible_content" "local" {
  source {
    type   = "local"
    uri    = "${path.module}/ansible"
    subdir = "playbooks"
  }
}

# A release archive, verified by sha256.
resource "ansible_content" "release" {
  source {
    type   = "tarball"
    uri    = "https://example.com/releases/site-1.4.0.tar.gz"
    sha256 = "0000000000000000000000000000000000000000000000000000000000000000"
  }
}

# One collection from Galaxy.
resource "ansible_content" "posix" {
  source {
    type = "galaxy"
    uri  = "ansible.posix"
    ref  = "2.0.0"
  }
}

output "site_path" {
  value = ansible_content.site.path
}
