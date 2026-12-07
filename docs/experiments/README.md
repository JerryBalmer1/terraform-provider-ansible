# Experiments

Up: [CLAUDE.md](../../CLAUDE.md)

Measured answers to questions the research in [docs/research](../research/00-synthesis.md) left open (synthesis §5 Q14). Each has a reproducible `run.ps1` (pwsh 7) and a throwaway provider under `NN-*/provider/` with its own `go.mod`, so it never builds into the real provider. Run on Windows 11, Go 1.27, 2026-11-04.

The experiment modules build with `GOWORK=off`, because the root `go.work` does not list them; each `run.ps1` sets it for its `go build` and restores the previous value.

- [01-response-size.md](01-response-size.md): Terraform 1.16.7 and 1.17.1 accept provider responses and action progress messages of at least 64 MiB; there is no 4 MB cap.
- [02-writeonly-action.md](02-writeonly-action.md): framework v1.19.0 rejects every non-null WriteOnly action argument; with that check bypassed, Terraform core keeps ephemeral values out of plan, state and logs but stores non-ephemeral WriteOnly values in the plan file.
- [03-opentofu-schema.md](03-opentofu-schema.md): OpenTofu 1.12.11 and 1.13.8 load a provider whose schema has actions and list resources and drop those parts; any `action` block or `action_trigger` makes the whole configuration fail.
- [04-podman-socket.md](04-podman-socket.md): the container target's real-engine Exec gate tests and the Runner gate tests pass against Podman 4.9.3's Docker-compatible socket, rootful and rootless, on a GitHub-hosted ubuntu-24.04 runner (CI run 47585833391). Nothing else was measured; the note lists what was not tested.
- [05-docker-desktop-published-ports.md](05-docker-desktop-published-ports.md): on Docker Desktop 4.78.0 (WSL2), a container port published with an engine-chosen host port has a different number on the Windows side and inside the engine, so the engine cannot dial `127.0.0.1:<port from docker port>`; a fixed host port makes both equal and pushes and pulls work.
- [06-podman-compatibility.md](06-podman-compatibility.md): inventory of 25 Docker assumptions in the container target, provider, tests and tooling, read from source and marked with what is known for Podman rootful and rootless; the EEBuild, E2E, Content, Drift, SSH and Registry gates are added to the CI `podman` jobs with a predicted outcome each (not yet measured); no local run (no Podman on the machine); ends with an ordered work list and a RHEL/SELinux section.
