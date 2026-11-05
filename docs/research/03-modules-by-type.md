# Lane 3: Modules by type, installation and discovery

Status: research only. No Go code. Date of research: 2026-11-04.
Baseline versions observed today:
- ansible-core **2.22.0** (released 2026-11-02), with maintenance releases 2.21.6, 2.20.11, 2.19.15 and 2.18.20 on the same day. Source: https://github.com/ansible/ansible/releases
- ansible.windows **3.9.2** (2026-10-25). Source: https://github.com/ansible-collections/ansible.windows/releases
- community.windows **3.3.0**, the version shown on the win_psmodule doc page. Source: https://docs.ansible.com/ansible/latest/collections/community/windows/win_psmodule_module.html

Scope: five content types (Ansible collection, Ansible role, Python package, system package, PowerShell module). For each type this covers how it is declared, how it is installed on the controller (host or EE image) and on a target, how to enumerate what is installed, how to pin and verify, and what "installed" means for a data source. It then covers the Windows controller reality, Windows targets, and the proposed HCL.

---

## 0. TL;DR

1. **Native Windows cannot be an ansible-core controller.** This is a hard technical fact, not just a support-policy statement:
   - `ansible/cli/__init__.py` imports `ansible.utils.display`, which does an unconditional top-level `import fcntl`, `import termios` and `import tty`. All three modules exist only on POSIX.
   - `ansible/utils/multiprocessing.py` calls `multiprocessing.get_context('fork')`, and the fork start method is unavailable on Windows.
   - `ansible-runner` depends on `pexpect`, and `pexpect.spawn` is "not available on Windows".
   - Both projects declare only `Operating System :: POSIX` in their packaging metadata.

   **Verdict: an execution target named `local` is NOT valid on a native Windows host.** On Windows the provider must use `container` (Docker Desktop, WSL2 backend by default), or an explicit, opt-in `wsl` target. Ansible's own docs say WSL "is not supported by Ansible and should not be used for production systems". Do not silently remap `local` to either.
2. **The provider binary itself (Go) runs natively on Windows.** Anything the provider does in-process works on Windows: parsing requirements, rendering the EE Containerfile and build context, hashing, and talking HTTP to Galaxy or git. Only steps that shell out to ansible-core, ansible-galaxy or ansible-runner need a POSIX runtime.
3. **Windows targets: prefer `psrp`** when the controller can reach WinRM. Use `ssh` (officially supported since ansible-core 2.18, Windows Server 2022+ built-in OpenSSH ≥ 7.9.0.0) when SSH is the fleet standard. Keep `winrm` only for legacy setups.
4. **PowerShell modules on targets** go through `community.windows.win_psmodule` / `win_psmodule_info`. These depend on PowerShellGet v2 and have no PSResourceGet support. For PSResourceGet, the only route today is `ansible.windows.win_powershell` running `Install-PSResource` / `Get-InstalledPSResource`. I found no PSResourceGet-native Ansible module.
5. **Use two data sources plus a list resource.**
   - `ansible_requirements` is pure, offline and in-process. It normalizes all five types into canonical files and hashes, and feeds the EE resource.
   - `ansible_modules` reports what is installed in a given scope: `controller`, `image` or `target`. Enumerating a target across a fleet is better suited to a Terraform 1.14 `list` resource or an action (see Lane 4 question).

---

## 1. Per-type matrix

Legend: **C** = controller host (POSIX/WSL). **EE** = execution-environment image (built by the Docker provider from our Containerfile). **T** = managed target.

### 1.1 Ansible collection

| Aspect | Detail |
|---|---|
| Declared | `requirements.yml` → `collections:` list. Each entry is a bare name or a map with `name`, `version`, `source`, `type`, `signatures`. `type` ∈ `galaxy`, `git`, `url`, `file`, `dir`, `subdirs`; it is inferred from `name` if omitted. [collections_installing] In an EE v3 definition the same content goes under `dependencies.galaxy`, either as a file path or inline. [builder-def] |
| Version syntax | `*` (default), `==`, `!=`, `>=`, `>`, `<=`, `<`, comma-combined (e.g. `>=1.0.0,<2.0.0`). Pre-releases are ignored unless pinned with `==`. For `type: git`, `version` is a branch or commit-ish. [collections_installing] |
| Git/URL forms | `git+https://host/org/repo.git,<ref>`. To select a subdirectory: `git+https://…/repo.git#/namespace/collectionA/,<sha>`. Docs warn against embedding credentials in the URI. [collections_installing] |
| Private servers (Automation Hub / Galaxy NG) | `ansible.cfg` `[galaxy] server_list = a,b`, plus one `[galaxy_server.<id>]` section per server with `url` (must end with `/`), `token` or `username`/`password`, `auth_url` (Keycloak SSO), `client_id`, `validate_certs`, `timeout`. Env-var form: `ANSIBLE_GALAXY_SERVER_{ID}_{KEY}`. Servers are searched in list order. [collections_installing] |
| Install on C | `ansible-galaxy collection install -r requirements.yml -p <path>`. Ansible appends `ansible_collections` to the path unless it is already the parent directory name. Default path is `~/.ansible/collections`. Flags in 2.22 include `--offline`, `--force`, `--force-with-deps`, `-n/--no-deps`, `-U/--upgrade`, `--pre`, `--no-cache` and the signature flags below. [collections_installing] [galaxy-cli] Also verified in source: https://github.com/ansible/ansible/blob/v2.22.0/lib/ansible/cli/galaxy.py |
| Install in EE | ansible-builder runs the galaxy stage from `dependencies.galaxy`. It then reads each collection's `meta/execution-environment.yml`, falling back to root `requirements.txt` and `bindep.txt`, and merges those Python and system deps. Collection deps can be excluded with `dependencies.exclude.{python,system,all_from_collections}` (builder ≥ 3.1). [builder-def] [builder-collmeta] |
| Install on T | Not applicable. Collections run on the controller. Their modules are shipped to targets per task (AnsiballZ for Python modules, PowerShell exec wrapper for Windows). There is nothing to "install" on a target. |
| Enumerate | `ansible-galaxy collection list --format json` (choices `human`, `yaml`, `json`). The JSON shape is `{ "<collections_path>": { "<namespace.name>": { "version": "x.y.z" } } }`, verified in source (galaxy.py lines ~1658–1726 at v2.22.0). The same FQCN can appear under several paths, and the first path on `COLLECTIONS_PATHS` wins. For plugin-level discovery, `ansible-doc -t <type> --list --json` (`-j`), where `<type>` comes from `DOCUMENTABLE_PLUGINS` plus `role` and `keyword`. Source: https://github.com/ansible/ansible/blob/v2.22.0/lib/ansible/cli/doc.py |
| Pin and verify | Pin with `version: "==x.y.z"` or a git SHA. Signature verification uses `--keyring` (or `ANSIBLE_GALAXY_GPG_KEYRING`), `--signature` / `signatures:` in requirements.yml, `--required-valid-signature-count` (an integer or `all`; a `+` prefix fails if no valid signature), `--ignore-signature-status-code(s)` and `--disable-gpg-verify`. **Signature verification applies only to collections from a distribution server, not git/url/dir.** After installation, `ansible-galaxy collection verify` re-checks the MANIFEST/FILES hashes against the server, or locally with `--offline`. [collections_installing] [galaxy-cli] |
| "Installed" for a data source | Scoped to a collections search path set, either on C or inside an EE image. The answer is the effective set (first-match-wins across paths) plus shadowed duplicates, reported separately. |

### 1.2 Ansible role

| Aspect | Detail |
|---|---|
| Declared | `requirements.yml` → `roles:` list with `src` (required), `scm` (`git` or `hg`), `version` (tag, commit or branch) and `name`. `src` may be a Galaxy `namespace.role`, a git URL (`git+https://`, `git@host:`), or a `.tar.gz`/`.tar.bz2`/`.tar.xz` URL. `include:` lets one file pull in others. [galaxy-user] |
| Version syntax | **No ranges for roles.** [galaxy-user] [collections_installing] |
| Install on C | `ansible-galaxy role install -r requirements.yml -p <roles_path>`. The default is the first writable directory of `~/.ansible/roles:/usr/share/ansible/roles:/etc/ansible/roles`. **`role install` has no `--keyring`, `--signature` or `--offline`.** [galaxy-user] [galaxy-cli] |
| Install in EE | ansible-builder's galaxy stage installs the roles listed in the same requirements file. I believe this works because builder runs `ansible-galaxy role install` in that stage, but I did not verify the exact invocation. |
| Install on T | Not applicable (controller-side content). |
| Enumerate | `ansible-galaxy role list` has **no `--format`** option. [galaxy-cli] Use `ansible-doc -t role --list --json` instead. `role` is in `TARGET_OPTIONS` in doc.py v2.22.0, but it only lists roles that have `meta/argument_specs.yml`. I have not verified the latter behavior; treat it as an assumption. Fallback: walk `roles_path` and read each role's `meta/main.yml` and `meta/.galaxy_install_info`. I have not verified the field names in `.galaxy_install_info`. |
| Pin and verify | Pin with a git SHA in `version`. There is no built-in signature verification for roles. The provider should compute its own content hash (sorted file tree SHA-256) and expose it. |
| "Installed" | Same scoping as collections. Roles **inside** collections are enumerated through the collection, not the roles path. |

### 1.3 Python package

| Aspect | Detail |
|---|---|
| Declared | PEP 508 lines in `requirements.txt`, or inline under `dependencies.python` in EE v3. `ansible_core` and `ansible_runner` are separate keys (`package_pip:`) in EE v3. [builder-def] Collection-supplied deps come from `meta/execution-environment.yml` or root `requirements.txt`. [builder-collmeta] |
| Install on C | `pip install -r requirements.txt` into a dedicated venv. The provider should own that venv and never touch the system interpreter. ansible-core 2.22 requires **Python ≥ 3.13 on the controller**: `_PY_MIN = (3, 13)` in https://github.com/ansible/ansible/blob/v2.22.0/lib/ansible/cli/__init__.py, and `requires-python = ">=3.13"` in https://github.com/ansible/ansible/blob/v2.22.0/pyproject.toml |
| Install in EE | The builder stage builds wheels and the final stage installs them (builder-def phases `prepend_builder`/`append_builder`). [builder-def] |
| Install on T | `ansible.builtin.pip`, typically into a venv on the target, needed only when a module requires a target-side library. |
| Enumerate | `pip inspect` (pip ≥ 22.2; JSON format `version: "1"`, declared stable in pip 23.0). It returns `installed[]` with `metadata`, `metadata_location`, `direct_url`, `requested` and `installer`, plus top-level `environment` (marker values). Tools must check `version` before parsing. [pip-inspect] [pip-inspect-report] `pip list --format json` is the lighter alternative (name and version only). |
| Pin and verify | `==` pins plus hash-checking mode (`--hash=sha256:…` / `--require-hashes`). When any hash is present, every requirement must have one and must be pinned. [pip-secure] |
| "Installed" | One interpreter or venv. The data source must name the interpreter path, because an EE or controller can hold several. |

### 1.4 System package

| Aspect | Detail |
|---|---|
| Declared | `bindep.txt`, or inline under `dependencies.system` in EE v3. [builder-def] Line format: `pkgname [selectors] constraints`. Selectors include profiles and `platform:rpm`/`platform:dpkg`, `!` negates, and constraints look like `>=3.7,<=3.8`. [bindep] For collections, builder installs **only entries with no profile**. `compile` entries are build-only, and `epel` turns on EPEL. Collections should tag `[platform:rpm]`. [builder-collmeta] |
| Install on C | Out of scope for the provider. It should report missing packages (`bindep -b`, which exits 1 if any are missing) [bindep] but **never** run `dnf`/`apt` on the user's host. |
| Install in EE | The builder runs bindep and dnf/microdnf (`options.package_manager_path`) in the base/final stages. [builder-def] |
| Install on T | `ansible.builtin.package` / `dnf` / `apt`. On Windows: `ansible.windows.win_package` (MSI/EXE) or chocolatey (`chocolatey.chocolatey`). I did not verify a winget module in any collection. |
| Enumerate | On T (POSIX): `ansible.builtin.package_facts` returns `ansible_facts.packages` as `{name: [{name, version, source, …}]}`, with managers including rpm/dnf/dnf5/apt/apk/pacman/zypper/portage/pkg. The `strategy` option is `first` or `all`. **posix only.** [package_facts] In EE: `rpm -qa --qf` for UBI-based images (implied by the builder's dnf default). On Windows T: `ansible.windows.win_package` has no list mode that I verified, so I don't know of an official "list installed MSIs" module. The fallback is `win_powershell` reading the Uninstall registry keys. |
| Pin and verify | bindep supports version constraints. [bindep] Real reproducibility comes from pinning the **base image digest**, which is the Docker provider's job. |
| "Installed" | For EE: the image's package DB. For T: package_facts. Never the Windows host. |

### 1.5 PowerShell module

| Aspect | Detail |
|---|---|
| Declared | **Not part of ansible-builder v3 schema.** The v3 `dependencies` keys are `ansible_core`, `ansible_runner`, `galaxy`, `python`, `system`, `python_interpreter` and `exclude`. [builder-def] So per the agreed decision this is our extension. I propose a `powershell` block of `{name, version (NuGet range), repository, prerelease}` that the provider renders into `additional_build_files` + `additional_build_steps.append_final` (`pwsh -c Install-PSResource … -Scope AllUsers -TrustRepository`). This assumes `pwsh` is in the EE image; I have not verified UBI9 pwsh packaging. |
| Install on C/EE | `Install-PSResource` (PSResourceGet). It is inbox in **PowerShell 7.4+**, side by side with PowerShellGet/PackageManagement. Windows PowerShell 5.1 ships PowerShellGet **1.0.0.1**, and "All versions of PowerShellGet v1.x are no longer supported". [ms-install-psget] An EE only needs PSResourceGet if controller-side pwsh content is used. Example: `ansible.windows.win_powershell` gained non-Windows target support in 3.6.0, which requires ansible-core 2.22. [win_powershell] |
| Install on T (Windows) | (a) `community.windows.win_psmodule`, which takes `name`, `state` (`present`/`absent`/`latest`), `required_version`/`minimum_version`/`maximum_version`, `repository`, `username`/`password`, `allow_clobber`, `skip_publisher_check`, `accept_license`, `allow_prerelease` and `force`. It **requires PowerShellGet ≥ 1.6.0, PackageManagement ≥ 1.1.7 and the NuGet provider ≥ 2.8.5.201**, and auto-bootstraps them on PS 5.x. [win_psmodule] Repositories are managed with `community.windows.win_psrepository`. (b) `ansible.windows.win_powershell` running `Install-PSResource`. This is the only PSResourceGet path; `$Ansible.Changed` must be set by the script. [win_powershell] Searching community.windows for "PSResourceGet" returns 0 hits (GitHub code search, repo:ansible-collections/community.windows). |
| Enumerate | On T: `community.windows.win_psmodule_info` (PowerShellGet-based) returns `modules[]` with `name`, `version`, `guid`, `repository`, `installed_location`, `module_base`, `exported_*`, `compatible_ps_editions`, etc. [win_psmodule_info] With PSResourceGet: `Get-InstalledPSResource [-Name] [-Version <NuGet range>] [-Path] [-Scope CurrentUser/AllUsers]`, which returns `PSResourceInfo`. [get-installedpsresource] Lowest common denominator: `Get-Module -ListAvailable`. [ms-install-psget] |
| Pin and verify | NuGet range syntax (`[1.0,2.0)`). Note: a bare `1.0.0.0` means **exact**, not a minimum. [get-installedpsresource] I did not research Authenticode or publisher verification in depth beyond `skip_publisher_check`. |
| "Installed" | Per PowerShell edition and scope (5.1 vs 7.x paths, CurrentUser vs AllUsers). The data source must report `edition`, `scope` and `path`. |

---

## 2. Windows controller reality

### 2.1 Evidence

| Claim | Source |
|---|---|
| "Windows without WSL is not natively supported as a control node" | https://docs.ansible.com/ansible/latest/installation_guide/intro_installation.html |
| "Ansible cannot run on Windows as the control node due to API limitations on the platform"; WSL "is not supported by Ansible and should not be used for production systems" | https://docs.ansible.com/ansible/latest/os_guide/intro_windows.html |
| `utils/display.py` has unconditional top-level `import fcntl`, `import termios` and `import tty` at v2.22.0. Every CLI imports it (`cli/__init__.py` line ~94: `from ansible.utils.display import Display`). | https://github.com/ansible/ansible/blob/v2.22.0/lib/ansible/utils/display.py , https://github.com/ansible/ansible/blob/v2.22.0/lib/ansible/cli/__init__.py |
| `context = multiprocessing.get_context('fork')`. Fork is not a valid start method on Windows. | https://github.com/ansible/ansible/blob/v2.22.0/lib/ansible/utils/multiprocessing.py |
| `fcntl` is also imported in `_internal/_locking.py`, `parsing/vault/__init__.py`, `module_utils/basic.py`, `plugins/connection/ssh.py` and `plugins/connection/__init__.py` | GitHub code search `"import fcntl" repo:ansible/ansible path:lib/ansible` |
| ansible-core `pyproject.toml` classifier is `Operating System :: POSIX` only | https://github.com/ansible/ansible/blob/v2.22.0/pyproject.toml |
| ansible-runner imports `pexpect` (default `runner_mode` is pexpect). Its classifier is `Operating System :: POSIX`. | https://github.com/ansible/ansible-runner/blob/devel/src/ansible_runner/runner.py , https://github.com/ansible/ansible-runner/blob/devel/pyproject.toml |
| "pexpect.spawn and pexpect.run() are not available on Windows" | https://pexpect.readthedocs.io/en/stable/overview.html |
| Docker Desktop for Windows uses WSL 2 by default (Hyper-V optional). It requires Win10 22H2 (19045) or Win11 23H2 (22631) Enterprise/Pro/Education, and WSL ≥ 2.1.5. | https://docs.docker.com/desktop/setup/install/windows-install/ |

### 2.2 What works natively on Windows

| Capability | Native Windows | Needs WSL or container |
|---|---|---|
| Provider binary (Go), plan/apply | Yes | |
| Parse and normalize requirements.yml / requirements.txt / bindep.txt / PS module lists (in Go) | Yes | |
| Render EE `execution-environment.yml` + Containerfile + build context (in Go) | Yes (all string and file work) | |
| Fetch git/url/tarball collection sources (in Go, e.g. go-git + net/http) | Yes, if we implement it in Go | |
| Resolve versions against Galaxy/Automation Hub over HTTP (in Go) | Possible. I have not verified the Galaxy v3 API endpoints (see Needs). | |
| GPG signature verification of collections | Only if implemented in Go (e.g. an OpenPGP library against MANIFEST.json). `ansible-galaxy` shells out to gpg, which I believe but did not verify in source. | `ansible-galaxy … --keyring` |
| `ansible-galaxy`, `ansible-doc`, `ansible-playbook`, `ansible-inventory`, `ansible-vault` CLIs | **No.** They fail at import of `fcntl`/`termios`. | Yes |
| `ansible-runner` | **No** (pexpect) | Yes |
| `ansible-builder build` | Not useful. It needs a container runtime and calls podman/docker. I did not verify whether builder itself imports POSIX-only modules. The family's design has the Docker provider build anyway. | |

### 2.3 Verdict: "local" on Windows

**A `local` execution target is not valid on a native Windows host.** The provider should:
1. Detect `runtime.GOOS == "windows"` and fail validation of `execution_target = "local"` with a diagnostic that names the alternatives. **Do not auto-remap.**
2. Offer two explicit alternatives on Windows:
   - **`container` (recommended default on Windows).** Runs the EE image through the container runtime (Docker Desktop's Linux engine). This is the only path that matches production semantics and the "EE is the single structured container" decision. Bind-mount paths need Windows→Linux path translation, and Lane 2 should confirm how ansible-runner/navigator handle this.
   - **`wsl` (opt-in, marked "unsupported upstream / dev only").** Executes `wsl.exe -d <distro> -- ansible-runner …`, translating paths through `/mnt/<drive>/…` or `wslpath`. The cited Ansible text says WSL must not be used for production, so the provider docs must repeat that warning. I have not verified `wsl.exe` argument and exit-code behavior in this lane.
3. Keep `local` meaning "a POSIX host where the provider runs, with ansible-core in a provider-managed venv". It is valid on Linux and macOS, and also valid when the Terraform process itself runs *inside* WSL. The provider then sees `GOOS=linux`, so nothing special is needed.

---

## 3. Windows target

### 3.1 Connection plugin choice

| Plugin | Status | Notes |
|---|---|---|
| `psrp` | Supported | Needs `pypsrp` on the controller/EE (docs currently say `pypsrp<=1.0.0`). Supports a Negotiate auth that tries Kerberos and falls back to NTLM. Docs call it "less susceptible to timeout issues when the Windows node is under load". [winrm-doc] [intro_windows] |
| `winrm` | Supported | Needs `pywinrm>=0.4.0`. Kerberos or NTLM must be chosen explicitly. Message encryption over HTTP needs pywinrm ≥ 0.3.0. [winrm-doc] |
| `ssh` | **Officially supported since ansible-core 2.18** ("The ssh connection plugin now officially supports targeting Windows hosts"). Only the **Windows-shipped** OpenSSH is supported, minimum **7.9.0.0**, which in practice means Windows Server 2022+. The default shell is cmd. Docs recommend `powershell.exe`, and `ansible_shell_type` must match the configured `DefaultShell`. Key auth suffers the double-hop problem (workaround: `become`). Kerberos tickets cannot be obtained from username/password, and password auth needs `sshpass`. | [windows_ssh] https://docs.ansible.com/projects/ansible/13/porting_guides/porting_guide_core_2.18.html |

Supported target OS floor: "Windows Server 2016 or Windows 10 or newer", with PowerShell 5.1 inbox. [intro_windows]

**Recommendation.** The Ansible docs themselves do not rank the three plugins. [winrm-doc] [intro_windows] This ranking is my design recommendation:
1. Default to **`psrp`** over HTTPS (5986), using cert validation or `ansible_psrp_ca_cert`, with Kerberos in domains and NTLM/cert for workgroups. Reasons: Negotiate auth and better behavior under load.
2. Offer **`ssh`** as a first-class alternative for Server 2022+ and Windows 11 fleets that already standardize on OpenSSH. It is the only option that needs no extra Python library and reuses the same transport as Linux. The provider must set `ansible_shell_type`.
3. Keep `winrm` only for compatibility.

The EE must ship `pypsrp` (and optionally `pywinrm`, plus `[credssp]` extras) when any Windows host uses psrp/winrm. The `ansible_requirements` data source should be able to *derive* this from the inventory's connection settings (see Needs, Lane 2).

### 3.2 Getting PowerShell modules onto a Windows target

- **PowerShellGet path:** `community.windows.win_psrepository` (register a private feed), then `community.windows.win_psmodule` (install or pin), then `community.windows.win_psmodule_info` (enumerate). [win_psmodule] [win_psmodule_info] On first run under PS 5.x it bootstraps NuGet ≥ 2.8.5.201 and PowerShellGet ≥ 1.6.0. [win_psmodule]
- **PSResourceGet path:** `ansible.windows.win_powershell` with a script that ensures `Microsoft.PowerShell.PSResourceGet` exists (`Install-Module Microsoft.PowerShell.PSResourceGet -Repository PSGallery`, per [ms-install-psget]), then runs `Install-PSResource` / `Get-InstalledPSResource`. The script sets `$Ansible.Changed` and returns structured data through `$Ansible.Result`. [win_powershell] [get-installedpsresource]
- I found **no** `microsoft.powershell` or other PSResourceGet-native Ansible collection. A GitHub code search of community.windows for "PSResourceGet" returned 0 results, and a web search found nothing. I don't know whether one exists on Galaxy under another namespace.
- Recommendation: the provider should ship **its own small role or playbook** inside a provider-owned collection, built on `win_powershell` and PSResourceGet. Reasons: modern and NuGet-range aware, and it works on both 5.1 (after bootstrap) and 7.x. Fall back to `win_psmodule` when a user opts in.

### 3.3 Facts returned from Windows

- `ansible.windows.setup` (ansible.windows 3.9.2) has `gather_subset` (default `all`, `!` negation, and `!all,!min` for nothing), `gather_timeout` (default 10 s) and `fact_path` (`.ps1` files run, `.json` files read, each named after its file). It also includes `facter_*` facts if facter is installed. Some facts may be missing under limited accounts. [win-setup]
- The doc page does **not** list the Windows subset names. I did not open `setup.ps1` to enumerate them, so I don't know the authoritative subset list (see Section 6).
- I did not verify the mechanism that routes `ansible.builtin.setup` to the Windows implementation. The doc page does not mention it.

---

## 4. Proposed HCL schema

Design rules:
- `ansible_requirements` is **pure**: in-process, no subprocess, works on Windows. It is the typed source of truth that feeds the EE resource. The Docker provider consumes the EE resource's outputs, never this data source directly.
- `ansible_modules` **observes**. It needs a POSIX runtime (`controller`/`image`) or a connection (`target`).
- The `scope` attribute makes "installed where" explicit, and the two are never mixed in one read.

### 4.1 `data "ansible_requirements"`

```hcl
data "ansible_requirements" "web" {
  # --- inputs: any mix of files and inline blocks; merged + de-duplicated ---
  galaxy_file = "${path.module}/requirements.yml"   # optional
  python_file = "${path.module}/requirements.txt"   # optional
  bindep_file = "${path.module}/bindep.txt"         # optional

  collection {
    name    = "ansible.windows"
    version = "==3.9.2"
    source  = "galaxy"              # galaxy | git | url | file | dir | subdirs
    server  = "automation_hub"      # refers to galaxy_server below; optional
    signatures = ["https://hub.example.com/sigs/ansible-windows-3.9.2.asc"]
  }
  collection {
    name    = "git+https://github.com/acme/collections.git#/acme/net/"
    source  = "git"
    version = "7b60ddc245bc416b72d8ea6ed7b799885110f5e5"   # git: commit-ish
  }

  role {
    src     = "git+https://github.com/acme/ansible-role-iis.git"
    version = "v1.4.2"              # roles: exact ref only, no ranges
    name    = "acme.iis"
  }

  python_package {
    requirement = "pypsrp==0.8.1"   # PEP 508 line
    hashes      = ["sha256:..."]    # optional; if any set, all must be set
  }

  system_package {
    line = "krb5-workstation [platform:rpm]"   # bindep line, verbatim
  }

  powershell_module {
    name       = "Microsoft.PowerShell.PSResourceGet"
    version    = "[1.1.1, 2.0.0)"   # NuGet range
    repository = "PSGallery"
    prerelease = false
    scope      = "AllUsers"         # for EE install; target installs are separate
  }

  galaxy_server {
    id       = "automation_hub"
    url      = "https://console.redhat.com/api/automation-hub/content/published/"
    auth_url = "https://sso.redhat.com/auth/realms/redhat-external/protocol/openid-connect/token"
    # token comes from an ephemeral / write-only attribute on the EE resource, never here
  }

  # derive extra deps from connection types used (adds pypsrp / pywinrm / sshpass etc.)
  connection_plugins = ["psrp", "ssh"]

  # signature policy carried to every galaxy install step
  signature_policy {
    keyring_path                = "${path.module}/galaxy.kbx"
    required_valid_signatures   = "+all"
    ignore_status_codes         = []
  }
}

# --- computed outputs ---
# data.ansible_requirements.web.requirements_yml    (string, canonical, sorted)
# data.ansible_requirements.web.requirements_txt    (string)
# data.ansible_requirements.web.bindep_txt          (string)
# data.ansible_requirements.web.powershell_psd1     (string; PSResourceGet -RequiredResourceFile format, TBC)
# data.ansible_requirements.web.collections         (list(object({fqcn, source_type, version_spec, pinned, server})))
# data.ansible_requirements.web.roles, .python_packages, .system_packages, .powershell_modules
# data.ansible_requirements.web.unpinned            (list(string)) -- everything not exactly pinned
# data.ansible_requirements.web.content_hash        (sha256 over canonical outputs; EE rebuild trigger)
# data.ansible_requirements.web.diagnostics_warnings (list(string)) e.g. "roles do not support ranges"
```

Validation the data source performs:
- Rejects version ranges on roles. [galaxy-user]
- Warns when `signatures` is set on non-galaxy sources, since verification only applies to distribution-server collections. [collections_installing]
- Enforces all-or-none `hashes`. [pip-secure]
- Warns on bare PS versions, which mean "exact". [get-installedpsresource]

### 4.2 `data "ansible_modules"`

```hcl
# (a) What is inside an EE image (built by the Docker provider)
data "ansible_modules" "ee" {
  scope = "image"
  image = {
    ref    = docker_image.ee.repo_digest     # typed input from Docker provider root-module wiring
  }
  execution_target = "container"             # required on Windows hosts
  types = ["collection", "python_package", "system_package", "powershell_module", "plugin"]
  plugin_types = ["module", "lookup", "filter"]  # for ansible-doc --list --json
  python_interpreter = "/usr/bin/python3"
}

# (b) What is installed on the controller (POSIX host, or WSL distro on Windows)
data "ansible_modules" "ctl" {
  scope            = "controller"
  execution_target = "local"       # invalid when provider runs on native Windows
  # execution_target = "wsl"; wsl_distribution = "Ubuntu-24.04"
  collections_paths = ["~/.ansible/collections"]
  roles_paths       = ["~/.ansible/roles"]
  venv_path         = "~/.terraform-provider-ansible/venvs/core-2.22"
  types             = ["collection", "role", "python_package"]
}

# (c) What is installed on one target host (single-host read)
data "ansible_modules" "dc01" {
  scope            = "target"
  host_id          = ansible_host.dc01.id     # resource from this provider
  execution_target = "container"
  image            = { ref = docker_image.ee.repo_digest }
  types            = ["system_package", "powershell_module", "python_package"]
  powershell = {
    backend = "psresourceget"    # psresourceget | powershellget | get_module
    name    = "*"
  }
  gather_facts_subset = ["!all", "!min"]   # don't gather facts unless asked
}

# --- computed outputs (all scopes; empty lists where not applicable) ---
# .collections         list(object({ fqcn, version, path, shadowed = bool }))
# .roles               list(object({ name, version, path, source }))
# .plugins             map(list(object({ name, type, collection, short_description })))
# .python_packages     list(object({ name, version, requested, direct_url, installer }))
# .system_packages     list(object({ name, version, arch, manager }))
# .powershell_modules  list(object({ name, version, prerelease, repository, edition, scope, path }))
# .runtime             object({ ansible_core_version, python_version, os_family, pwsh_version })
# .content_hash        string   # comparable to ansible_requirements.content_hash
# .drift               list(object({ type, name, wanted, found })) # when requirements = ... is set
```

Optional `requirements = data.ansible_requirements.web` input: the data source computes `drift`. Each scope uses these commands:
- `controller` and `image`: `ansible-galaxy collection list --format json`, `ansible-doc -t <t> --list --json`, `pip inspect`, `rpm -qa --qf …`, and `pwsh -c 'Get-InstalledPSResource | ConvertTo-Json'`.
- `target`: `package_facts`, `ansible.builtin.pip`-adjacent probing (TBD), and `win_powershell` with `Get-InstalledPSResource` or `win_psmodule_info`.

---

## 5. What "installed" should mean (decision proposal)

| Scope | Meaning | Authoritative for |
|---|---|---|
| `controller` | Effective content on the POSIX runtime that will actually run `ansible-runner` when `execution_target = local/wsl` | collections, roles, Python (venv) |
| `image` | Content baked into a specific **digest** of the EE image | collections, roles, Python, system packages, pwsh modules in the EE |
| `target` | State on a managed host | system packages, target-side Python, PowerShell modules |

Collections and roles are **never** "installed on a target". The schema should reject `scope = "target"` combined with `types` containing `collection` or `role`.

---

## What I found

- ansible-core 2.22.0 was released 2026-11-02, with 2.21.6, 2.20.11, 2.19.15 and 2.18.20 the same day — https://github.com/ansible/ansible/releases
- ansible-core 2.22 requires controller Python ≥ 3.13 — https://github.com/ansible/ansible/blob/v2.22.0/lib/ansible/cli/__init__.py , https://github.com/ansible/ansible/blob/v2.22.0/pyproject.toml
- Native Windows is not a supported control node. WSL is "not supported by Ansible and should not be used for production systems" — https://docs.ansible.com/ansible/latest/installation_guide/intro_installation.html , https://docs.ansible.com/ansible/latest/os_guide/intro_windows.html
- `display.py` imports `fcntl`, `termios` and `tty` unconditionally, and every CLI imports it — https://github.com/ansible/ansible/blob/v2.22.0/lib/ansible/utils/display.py , https://github.com/ansible/ansible/blob/v2.22.0/lib/ansible/cli/__init__.py
- ansible-core forces the `fork` multiprocessing context — https://github.com/ansible/ansible/blob/v2.22.0/lib/ansible/utils/multiprocessing.py
- ansible-runner depends on pexpect, and `pexpect.spawn` is unavailable on Windows. Both packages declare POSIX only — https://github.com/ansible/ansible-runner/blob/devel/pyproject.toml , https://pexpect.readthedocs.io/en/stable/overview.html
- Docker Desktop on Windows uses WSL 2 by default and needs Win10 22H2 / Win11 23H2 and WSL ≥ 2.1.5 — https://docs.docker.com/desktop/setup/install/windows-install/
- SSH to Windows targets has been officially supported since ansible-core 2.18. It supports only Windows-shipped OpenSSH ≥ 7.9.0.0 (Server 2022+). The default shell is cmd, and powershell is recommended. Double-hop and Kerberos limits apply — https://docs.ansible.com/ansible/latest/os_guide/windows_ssh.html , https://docs.ansible.com/projects/ansible/13/porting_guides/porting_guide_core_2.18.html
- Windows target floor is Server 2016 / Windows 10, with PS 5.1. The connection plugins are psrp, ssh and winrm, and psrp is "less susceptible to timeout issues" — https://docs.ansible.com/ansible/latest/os_guide/intro_windows.html
- Library requirements are `pypsrp<=1.0.0` and `pywinrm>=0.4.0`. Docs do not rank psrp vs winrm — https://docs.ansible.com/ansible/latest/os_guide/windows_winrm.html
- requirements.yml collection schema: `type` ∈ galaxy/git/url/file/dir/subdirs. Version operators, git `#/subdir/,ref` syntax, multi-server `server_list` / `auth_url`, and the signature flags are as described in Section 1.1 — https://docs.ansible.com/ansible/latest/collections_guide/collections_installing.html
- Signature verification applies only to distribution-server collections — same URL.
- Role requirements use `src`/`scm`/`version`/`name`, have no ranges, and default to the roles path `~/.ansible/roles:/usr/share/ansible/roles:/etc/ansible/roles` — https://docs.ansible.com/ansible/latest/galaxy/user_guide.html
- `ansible-galaxy collection list --format {human,yaml,json}`; the JSON shape is `{path:{fqcn:{version}}}`. `role list` has no `--format`. `ansible-doc` has `-j/--json`, `-l/--list` and `-t` including `role` — https://github.com/ansible/ansible/blob/v2.22.0/lib/ansible/cli/galaxy.py , https://github.com/ansible/ansible/blob/v2.22.0/lib/ansible/cli/doc.py , https://docs.ansible.com/ansible/latest/cli/ansible-galaxy.html
- EE v3 has 7 top-level keys. `dependencies` keys are ansible_core, ansible_runner, galaxy, python, system, python_interpreter and exclude (exclude needs builder ≥ 3.1). There are 8 build-step phases, and there is **no PowerShell key** — https://docs.ansible.com/projects/builder/en/latest/definition/
- Collection deps come from `meta/execution-environment.yml`, falling back to `requirements.txt` / `bindep.txt`. Only profile-less bindep entries are installed, and `compile` entries are build-only — https://docs.ansible.com/projects/builder/en/latest/collection_metadata/
- bindep syntax and `-b` behavior — https://docs.opendev.org/opendev/bindep/latest/readme.html
- `pip inspect` was added in 22.2, with format v1 stable since 23.0. Its fields are as listed in Section 1.3 — https://pip.pypa.io/en/stable/cli/pip_inspect/ , https://pip.pypa.io/en/stable/reference/inspect-report/
- pip hash-checking requires pins and all-or-none hashes — https://pip.pypa.io/en/stable/topics/secure-installs/
- `package_facts` is posix-only, and its managers and `strategy` are as listed in Section 1.4 — https://docs.ansible.com/ansible/latest/collections/ansible/builtin/package_facts_module.html
- PSResourceGet is inbox in PowerShell 7.4+. Windows PowerShell 5.1 ships PowerShellGet 1.0.0.1, and v1.x is unsupported — https://learn.microsoft.com/en-us/powershell/gallery/powershellget/install-powershellget
- `Get-InstalledPSResource` takes NuGet ranges, and a bare version means exact — https://learn.microsoft.com/en-us/powershell/module/microsoft.powershell.psresourceget/get-installedpsresource
- `win_psmodule` parameters and prerequisites (PowerShellGet ≥ 1.6.0, NuGet ≥ 2.8.5.201) — https://docs.ansible.com/ansible/latest/collections/community/windows/win_psmodule_module.html
- `win_psmodule_info` return fields; it requires PowerShellGet — https://docs.ansible.com/ansible/latest/collections/community/windows/win_psmodule_info_module.html
- community.windows contains win_psmodule, win_psmodule_info, win_psrepository, win_psrepository_info, win_psrepository_copy, win_psscript and win_psscript_info, with no PSResourceGet references — https://github.com/ansible-collections/community.windows/tree/main/plugins/modules
- `win_powershell`: `$Ansible.Changed` / `$Ansible.Result`, an `executable` option, and non-Windows targets since 3.6.0 with ansible-core 2.22 — https://docs.ansible.com/ansible/latest/collections/ansible/windows/win_powershell_module.html
- `ansible.windows.setup` options (`gather_subset`, `gather_timeout`, `fact_path`), documented at version 3.9.2 — https://docs.ansible.com/ansible/latest/collections/ansible/windows/setup_module.html
- ansible.windows latest release is 3.9.2 (2026-10-25) — https://github.com/ansible-collections/ansible.windows/releases

Reference keys used in the tables: [collections_installing] = the collections_installing URL above; [galaxy-cli] = ansible-galaxy CLI page; [galaxy-user] = galaxy user_guide; [builder-def] = builder definition page; [builder-collmeta] = builder collection_metadata page; [bindep] = bindep readme; [pip-inspect]/[pip-inspect-report]/[pip-secure] = pip pages; [package_facts]; [ms-install-psget]; [get-installedpsresource]; [win_psmodule]; [win_psmodule_info]; [win_powershell]; [win-setup]; [windows_ssh]; [winrm-doc]; [intro_windows]. Each corresponds to the URL listed in the bullet above.

## How far I got / what I could not verify

- **Verified from source** (ansible-core v2.22.0 tag): the POSIX-only imports, the fork context, the Python floor, the galaxy `--format` choices and JSON shape, and the ansible-doc flags. This is solid.
- **Docs only** (no source read): role installation inside ansible-builder, the signature flags' runtime behavior, and the PSResourceGet inbox version.
- **Not verified:**
  - The Galaxy/Automation Hub v3 HTTP API endpoints, needed if we resolve versions in Go.
  - Whether `ansible-galaxy` shells out to the `gpg` binary.
  - The exact `.galaxy_install_info` fields.
  - Whether `ansible-doc -t role --list` requires argument_specs.
  - The Windows `gather_subset` names (I did not read `setup.ps1`).
  - How `ansible.builtin.setup` dispatches to `ansible.windows.setup`.
  - Whether any winget or PSResourceGet-native Ansible module exists on Galaxy outside community.windows.
  - pwsh availability and packaging on UBI9 EE bases.
  - `wsl.exe` invocation, exit-code and path-translation semantics.
  - Whether ansible-builder itself imports POSIX-only modules.
  - The PSResourceGet `-RequiredResourceFile` format (the `powershell_psd1` output is marked TBC).
- I did not test anything on this Windows machine. All Windows-controller conclusions come from source and docs, not from running `python -c "import ansible.cli"` on Windows. A one-line test would confirm: on native Windows Python, run `pip install ansible-core && ansible --version` and expect `ModuleNotFoundError: No module named 'fcntl'`.
- The psrp-first recommendation is my judgment. The official docs do not rank the plugins.

## Needs from other lanes

1. **Lane 2:** Can `ansible-runner` (or navigator) run a one-shot **non-playbook command** inside an EE image, e.g. `ansible-galaxy collection list --format json` / `pip inspect`? Can it pass Windows host paths through Docker Desktop bind mounts? Assumption: we invoke `docker run <digest> <cmd>` through the container runtime ourselves for `scope = "image"` enumeration, and use runner only for playbooks.
2. **Lane 2:** Confirm whether ansible-builder v3 has any hook beyond `additional_build_steps`/`additional_build_files` for the PowerShell extension, and the exact build-stage order. Assumption: render a PS requirements file into `_build/` and `RUN pwsh -c Install-PSResource …` in `append_final`.
3. **Lane 2:** Does ansible-builder honor `signatures:` and the GPG keyring during its galaxy stage, and how is the keyring passed in? Assumption: via `additional_build_files` plus an `ANSIBLE_GALAXY_GPG_KEYRING` env var in `prepend_galaxy`.
4. **Lane 4:** Is a Terraform 1.14 **list resource** (`list "ansible_modules"` in `.tfquery.hcl`) the right primitive for fleet-wide target enumeration, with `data "ansible_modules"` limited to one host or one image? Can a data source take a `requires` dependency on an action's completion? Assumption: yes to the list resource, and no to the action dependency (data sources read at plan time).
5. **Lane 4:** Can a data source safely run a container/subprocess at plan time, given plan-time cost and `-refresh=false`? Is there a framework-recommended way to mark it "deferred until apply" when its `image.ref` is unknown? Assumption: return unknown and let Terraform defer.
6. **Lane 1:** Does the official `ansible/terraform-provider-ansible` expose any content or galaxy install primitive or data source, and how does it behave on Windows? Assumption: none, and it shells out to `ansible-playbook` (POSIX only).
7. **Lane 5:** How does marshallford/terraform-provider-ansible handle Windows hosts running the provider (does it reject them?), and does it have a requirements/galaxy primitive or a navigator-EE approach worth copying? Assumption: navigator + EE, no Windows-native path.
8. **Lane 2:** Does EDA or receptor have a Windows-native worker? Assumption: no. A receptor target means the work runs on a remote POSIX node, which is a valid "Windows controller" story.

## Proposed provider primitives from this lane

| Name | Kind | Purpose | Key attributes |
|---|---|---|---|
| `ansible_requirements` | data | Pure, in-process normalization of collections, roles, Python, system and PowerShell requirements into canonical files and hashes. Works on Windows. | `galaxy_file`, `python_file`, `bindep_file`, `collection{}`, `role{}`, `python_package{}`, `system_package{}`, `powershell_module{}`, `galaxy_server{}`, `signature_policy{}`, `connection_plugins`; out: `requirements_yml`, `requirements_txt`, `bindep_txt`, `powershell_psd1`, typed lists, `unpinned`, `content_hash` |
| `ansible_modules` | data | Report installed content for one scope: `controller`, `image` or single `target`. Optionally diffs against requirements. | `scope`, `execution_target` (`local`/`wsl`/`container`/`receptor`), `image.ref`, `host_id`, `types`, `plugin_types`, `venv_path`, `collections_paths`, `roles_paths`, `powershell.backend`, `requirements`; out: typed lists, `runtime`, `content_hash`, `drift` |
| `ansible_modules` | list | Fleet-wide target enumeration (Terraform 1.14 query), e.g. "all PS modules on all Windows hosts in group X". | `inventory_id`, `group`, `types`, `powershell.backend` |
| `ansible_content_install` | action | Install collections and roles into a **controller** path (`local`/`wsl`) from an `ansible_requirements` result, with the signature policy. Not needed for EE (the builder does it). | `requirements`, `collections_path`, `roles_path`, `execution_target`, `offline`, `force`, `keyring_ephemeral` |
| `ansible_target_packages` | action | Converge target-side packages: system (`package`/`win_package`), Python (`pip`) and PowerShell (`win_powershell` + PSResourceGet, or `win_psmodule`) through the provider-owned role. | `host_id`/`inventory_id`, `system_packages`, `python_packages`, `powershell_modules`, `powershell.backend`, `connection` |
| `ansible_controller_runtime` | data | Detect and validate the runtime for `execution_target`. Fails on `local` under native Windows, discovers WSL distros and the container runtime, and checks ansible-core and Python versions. | `execution_target`, `wsl_distribution`, `min_ansible_core`; out: `os`, `ansible_core_version`, `python_version`, `valid`, `reason` |
| `ansible_galaxy_server` | ephemeral | Short-lived Galaxy/Automation Hub token (`auth_url` exchange) for installs, never stored in state. | `url`, `auth_url`, `client_id`, `offline_token` (write-only); out: `token` |

(The EE definition resource itself, which emits the Containerfile and build context, is Lane 2's. This lane only feeds it through `ansible_requirements`.)

## Dependency order

1. `ansible_controller_runtime` (data) has no dependencies. Every primitive that shells out gates on it.
2. `ansible_galaxy_server` (ephemeral) has no dependencies. It is consumed by 3 and 5.
3. `ansible_requirements` (data) is pure and is used by 4, 5 and the EE resource.
4. **EE definition resource (Lane 2)** consumes `ansible_requirements` and emits the Containerfile and context, which goes to the **Docker provider** `docker_image` build (wired in the root module) and comes back as `image.ref`/digest.
5. `ansible_content_install` (action) depends on 1, 2 and 3. It is only for `local`/`wsl` targets and is independent of Docker.
6. `ansible_modules` (data):
   - `scope = controller` depends on 1 (+5).
   - `scope = image` depends on the **Docker provider** image digest (4) and a container runtime.
   - `scope = target` depends on host/inventory resources (other lanes), an EE image (4, Docker), and the connection deps (`pypsrp`/`pywinrm`) baked through 3.
7. `ansible_modules` (list) has the same dependencies as the `scope = target` data source.
8. `ansible_target_packages` (action) depends on host/inventory resources, an EE image (4, **Docker provider**) for the `container` target, and the provider-owned collection being present in that image (3 → 4).

Docker-provider-dependent: 4, 6 (image and target scopes), 7, and 8 when `execution_target = container`. On a native Windows host, **everything that executes Ansible depends on the Docker provider image** unless the user opts into `wsl` or `receptor`.
