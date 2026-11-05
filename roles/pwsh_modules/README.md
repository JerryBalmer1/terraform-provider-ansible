# pwsh_modules

Installs PowerShell modules on Windows targets with PSResourceGet
(`Install-PSResource`), through `ansible.windows.win_powershell`.

No Ansible module drives PSResourceGet: `community.windows.win_psmodule` uses
PowerShellGet v2 only. This role fills that gap.

## What it does

1. Makes sure `Microsoft.PowerShell.PSResourceGet` (at least
   `pwsh_modules_psresourceget_min_version`) is available. If it is missing, the
   role installs it from PSGallery with `Install-Module`, and on Windows
   PowerShell 5.1 it first bootstraps the NuGet package provider.
2. Registers the repositories in `pwsh_modules_repositories`, or updates them if
   they differ.
3. For each module in `pwsh_modules`, checks `Get-InstalledPSResource` with the
   requested version or range. It runs `Install-PSResource` only for modules
   that are not satisfied.

Each task sets `$Ansible.Changed`. A task reports `changed` only when it
installed or registered something, so a second run reports no changes. Check
mode reports what would be installed and installs nothing.

The install task registers `pwsh_modules_result`. Its `result.installed` lists
the modules that were installed and `result.present` lists those already
satisfied.

## Variables

| Variable | Default | Meaning |
|---|---|---|
| `pwsh_modules` | `[]` | List of `{name, version, repository, prerelease}`. `version` is a NuGet version or range: a bare `5.6.1` means exactly 5.6.1, and `[5.0.0,6.0.0)` is a range. |
| `pwsh_modules_scope` | `AllUsers` | `AllUsers` or `CurrentUser`. |
| `pwsh_modules_repository` | `PSGallery` | Repository for modules that do not name one. |
| `pwsh_modules_trust_repository` | `true` | Pass `-TrustRepository`. Without it, an untrusted repository prompts, and a prompt cannot be answered non-interactively. |
| `pwsh_modules_repositories` | `[]` | Repositories to register first: `{name, uri, trusted, priority}`. |
| `pwsh_modules_psresourceget_min_version` | `1.0.0` | Minimum PSResourceGet version. |
| `pwsh_modules_executable` | `""` | `win_powershell` executable. Leave it empty for Windows PowerShell 5.1. Set it to `pwsh.exe` to manage PowerShell 7's module paths. |

The `pwsh_modules` list has the same shape as the `powershell_modules_json`
output of `data.ansible_requirements`:

```yaml
pwsh_modules: "{{ lookup('ansible.builtin.env', 'PS_MODULES_JSON') | from_json }}"
```

## Requirements

- The `ansible.windows` collection on the controller, or in the execution
  environment.
- Targets running Windows PowerShell 5.1 (.NET Framework 4.7.2 or later), or
  PowerShell 7.4 or later, which bundles PSResourceGet.
- Network access from the target to the repositories.

## Testing

`tests/test.yml` installs two modules, runs the role again, and asserts that the
second run installed nothing. It needs a real Windows host, so copy
`tests/inventory.example.yml` and point it at one. No Windows host was available
when this role was written, so the role has been syntax-checked only and has
never been run against a target.
