# Invoke-Build tasks for Windows, where make is not installed: the same commands as the
# GNUmakefile targets build, lint, test, docs and testacc. Adapted from terraform-provider-gns3.
# Tasks: Build, Lint, Test (-Run) (default: all three), Sdk (vet, lint, tests and schema drift
# for the sdk/ module; Lint and Test depend on it), Docs, Install, Validate, TestAcc (-Run,
# -E2EImage), EEImage (-EEImageTag), Harness (-EEImageTag), Gated (-Gate, -E2EImage, -LogPath), Mutation
# (-Package, -Changed, -Base, -MinEfficacy, -MutationTimeoutMinutes, -GremlinsTimeoutMinutes, -StaleMinutes), Containers (-StaleMinutes) and
# Sweep (-StaleMinutes) for leaked test containers, ScriptTest (Pester tests of tools/sweep, tools/gated and tools/mutation).
# InvokeBuild must already be installed (Install-Module InvokeBuild -Scope CurrentUser); this
# script never installs anything when it is loaded.
[CmdletBinding()]
param(
    # The JerryBalmer1/docker provider repo that Install builds; defaults to the sibling checkout.
    [string]
    $DockerProviderDir = (Join-Path (Split-Path -Parent $PSScriptRoot) 'terraform-provider-docker'),

    # TestAcc: an EE image for TestAccPlaybookRunE2EContainer (sets ANSIBLE_E2E_IMAGE).
    # Empty skips that test.
    [string]
    $E2EImage = '',

    # Test and TestAcc: the go test -run pattern; narrow it to run one test. Empty means every
    # test for Test and TestAcc for TestAcc.
    [string]
    $Run = '',

    # EEImage: the tag for the test EE image built from internal/lineage/plugin/testee/Containerfile.
    [string]
    $EEImageTag = 'tfansible-test-ee:dev',

    # Gated: which opt-in test sets to run. Exec (ANSIBLE_EXEC_DOCKER_TEST), Runner
    # (ANSIBLE_RUNNER_DOCKER_TEST), EEBuild (ANSIBLE_EE_BUILD), E2E (ANSIBLE_ACC_E2E, TF_ACC),
    # Content (CONTENT_NETWORK), Drift (ANSIBLE_BUILDER_DRIFT), Registry (ANSIBLE_EXEC_REGISTRY_TEST,
    # authenticated registry pull; it publishes its registry on a fixed port, which Docker Desktop
    # needs: docs/experiments/05-docker-desktop-published-ports.md) and SSH (ANSIBLE_ACC_SSH, which also
    # needs an EE image: -E2EImage, else -EEImageTag). SSH is opt-in: not in the default list.
    [ValidateSet('Exec', 'Runner', 'EEBuild', 'E2E', 'Content', 'Drift', 'SSH', 'Registry')]
    [string[]]
    $Gate = @('Exec', 'Runner', 'EEBuild', 'E2E', 'Content', 'Drift', 'Registry'),

    # Gated: a file that also receives the go test output of every selected gate, each gate's output
    # after a "== gate <Name> (...)" header line. The file is replaced at the start of the task. Empty
    # (the default) writes no file. The console output and the pass/fail verdict are the same either way.
    [string]
    $LogPath = '',

    # Mutation: the package paths gremlins mutates, each relative to the repo root (a path covers
    # its subpackages).
    [string[]]
    $Package = @('./internal/exec', './internal/runner/events'),

    # Mutation: mutate only the non-test Go files of each package that changed since -Base (added,
    # modified or renamed; committed, uncommitted or untracked), by passing gremlins every other file
    # in the package as --exclude-files. A package with no changed file is reported and passes
    # without running gremlins. The efficacy gate applies to the restricted run as it does to a full
    # one. Without the switch the whole package is mutated, as before.
    [switch]
    $Changed,

    # Mutation -Changed: the ref changed files are measured against. Empty (the default) means HEAD~1
    # when the current branch is main, else the merge base of HEAD and origin/main.
    [string]
    $Base = '',

    # Mutation: the least test efficacy, in percent (killed / (killed + lived)), every package must
    # reach.
    [double]
    $MinEfficacy = 70,

    # Mutation: the hard limit, in minutes, for each baseline test run.
    [int]
    $MutationTimeoutMinutes = 20,

    # Mutation: the hard limit, in minutes, for each gremlins run. 0 (the default) means the same
    # as -MutationTimeoutMinutes. A large package needs more than its baseline does.
    [ValidateRange(0, 100000)]
    [int]
    $GremlinsTimeoutMinutes = 0,

    # Mutation, Containers, Sweep: test worker containers (worker label, root run id exec-test-* or
    # cancel-test-*) created more than this many minutes ago count as leaked. Keep it above
    # -MutationTimeoutMinutes so a parallel run's live containers are safe. Sweep with 0 removes
    # every test container.
    [double]
    $StaleMinutes = 30
)

# The version is read from GOLANGCI_LINT_VERSION in the GNUmakefile, the one place CI and make read too.
$GolangciLint = 'github.com/golangci/golangci-lint/v2/cmd/golangci-lint@' + (Select-String -Path (Join-Path $PSScriptRoot 'GNUmakefile') -Pattern '^GOLANGCI_LINT_VERSION\s*:=\s*(\S+)').Matches[0].Groups[1].Value

# Test-container sweep functions (Remove-TestContainers, Get-TestContainer, ...).
. (Join-Path $PSScriptRoot 'tools' 'sweep' 'Sweep.ps1')

# One gate of the Gated task (Invoke-GatedGate), kept apart so Pester can test it.
. (Join-Path $PSScriptRoot 'tools' 'gated' 'Gated.ps1')

# File selection for Mutation -Changed (Resolve-MutationBase, Get-ChangedGoFile, Get-MutationExcludePattern).
. (Join-Path $PSScriptRoot 'tools' 'mutation' 'Mutation.ps1')

# Mutation testing, run through go run so nothing is installed.
$Gremlins = 'github.com/go-gremlins/gremlins/cmd/gremlins@v0.7.0'

# Jerry's Terraform install, used when $env:TERRAFORM_EXE is unset. Windows only: on Linux the
# lookup goes straight to PATH.
$TerraformWindowsDefault = 'C:\Users\jlbal\AppData\Local\Programs\Terraform\terraform.exe'

# The terraform binary every task uses: $env:TERRAFORM_EXE, then (Windows only) the default install
# above, then terraform on PATH. Resolved once per build and cached.
function Resolve-Terraform {
    if ($script:TerraformExe) {
        return $script:TerraformExe
    }
    $candidates = @()
    if ($env:TERRAFORM_EXE) {
        if (-not (Test-Path -LiteralPath $env:TERRAFORM_EXE -PathType Leaf)) {
            throw "TERRAFORM_EXE is set to '$env:TERRAFORM_EXE', which is not a file."
        }
        $candidates += $env:TERRAFORM_EXE
    }
    elseif ($IsWindows -and (Test-Path -LiteralPath $TerraformWindowsDefault -PathType Leaf)) {
        $candidates += $TerraformWindowsDefault
    }
    else {
        $cmd = Get-Command terraform -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
        if ($cmd) { $candidates += $cmd.Source }
    }
    if (-not $candidates) {
        throw "terraform not found. Set TERRAFORM_EXE to its full path$(if ($IsWindows) { ", install it at $TerraformWindowsDefault" }), or put it on PATH."
    }
    $script:TerraformExe = (Resolve-Path -LiteralPath $candidates[0]).Path
    $script:TerraformExe
}

# Runs $Body with the resolved terraform first on PATH and in TF_ACC_TERRAFORM_PATH, so child
# processes (go test with terraform-plugin-testing, tfplugindocs) use the same binary as the
# tasks. Both variables are restored afterwards.
function Use-Terraform {
    param([Parameter(Mandatory)] [scriptblock] $Body)
    $exe = Resolve-Terraform
    $savedPath = $env:PATH
    $savedAcc = $env:TF_ACC_TERRAFORM_PATH
    $env:PATH = (Split-Path -Parent $exe) + [IO.Path]::PathSeparator + $env:PATH
    $env:TF_ACC_TERRAFORM_PATH = $exe
    try {
        & $Body
    }
    finally {
        $env:PATH = $savedPath
        if ($null -eq $savedAcc) { Remove-Item Env:TF_ACC_TERRAFORM_PATH -ErrorAction SilentlyContinue } else { $env:TF_ACC_TERRAFORM_PATH = $savedAcc }
    }
}

function Invoke-Native {
    param(
        [Parameter(Mandatory)]
        [string]
        $FilePath,

        [string[]]
        $Arguments = @()
    )
    & $FilePath @Arguments
    if ($LASTEXITCODE -ne 0) {
        throw "$FilePath $($Arguments -join ' ') failed with exit code $LASTEXITCODE"
    }
}

# Compiles every package, then builds only the provider binary into the repo root
# (tools/genskill is a main package too).
task Build {
    Invoke-Native go build, ./...
    Invoke-Native go build, -o, ., .
}

# The public sdk/ module (its own go.mod, joined through go.work): go vet, golangci-lint with the
# root .golangci.yml, unit tests, then TestSchemaDrift on its own so schema/ drift is visible.
# The root module's ./... does not reach into sdk/. Lint and Test depend on it; Invoke-Build runs
# it once per build.
task Sdk {
    Invoke-Native go '-C', sdk, vet, ./...
    Invoke-Native go '-C', sdk, run, $GolangciLint, run, --config, ../.golangci.yml, ./...
    Invoke-Native go '-C', sdk, test, ./..., -count=1
    Invoke-Native go '-C', sdk, test, ./internal/schemagen, -run, TestSchemaDrift, -count=1, -v
    Write-Host 'sdk: go vet, golangci-lint, tests and schema drift are clean.' -ForegroundColor Green
}

# Unit tests. terraform-plugin-testing gets the binary Resolve-Terraform finds. -Run is the
# go test -run pattern (default: all tests); it applies to the root module only, not to Sdk.
task Test Sdk, {
    $runArgs = if ($Run) { @('-run', $Run) } else { @() }
    Use-Terraform { Invoke-Native go (@('test', './...') + $runArgs + @('-count=1', '-timeout', '10m')) }
}

task Lint Sdk, {
    Invoke-Native go vet, ./...
    Invoke-Native go run, $GolangciLint, run, ./...
    # Tracked and untracked-but-not-ignored .go files only, so agent worktrees under
    # .claude/worktrees/ (gitignored) are not checked.
    $goFiles = @(git ls-files --cached --others --exclude-standard -- '*.go' | Where-Object { Test-Path -LiteralPath $_ })
    if ($LASTEXITCODE -ne 0) { throw "git ls-files failed with exit code $LASTEXITCODE" }
    $unformatted = if ($goFiles) { gofmt -l @goFiles } else { @() }
    if ($LASTEXITCODE -ne 0) { throw "gofmt -l failed with exit code $LASTEXITCODE" }
    if ($unformatted) {
        throw "gofmt needed:`n$($unformatted -join "`n")"
    }
    # terraform fmt over the doc examples and the root configs under stacks/.
    $tfDirs = @('examples', 'stacks') | Where-Object { Test-Path -LiteralPath $_ -PathType Container }
    $tf = Resolve-Terraform
    foreach ($dir in $tfDirs) {
        Invoke-Native $tf fmt, -check, -recursive, $dir
    }
    Write-Host "go vet, golangci-lint, gofmt and terraform fmt ($($tfDirs -join ', ')) are clean." -ForegroundColor Green
}

# The directory go install writes to: go env GOBIN, else GOPATH\bin.
function Get-GoBin {
    $bin = (go env GOBIN).Trim()
    if ($LASTEXITCODE -ne 0) { throw "go env GOBIN failed with exit code $LASTEXITCODE" }
    if (-not $bin) {
        $gopath = (go env GOPATH).Trim()
        if ($LASTEXITCODE -ne 0) { throw "go env GOPATH failed with exit code $LASTEXITCODE" }
        # GOPATH may list several directories; go install uses the first.
        $bin = Join-Path ($gopath -split [IO.Path]::PathSeparator)[0] 'bin'
    }
    $bin
}

# Installs both providers the stacks/ dev overrides point at: this one and JerryBalmer1/docker.
task Install {
    Invoke-Native go install, .
    if (-not (Test-Path -LiteralPath (Join-Path $DockerProviderDir 'go.mod') -PathType Leaf)) {
        throw "terraform-provider-docker not found at '$DockerProviderDir'. Pass -DockerProviderDir."
    }
    Push-Location -LiteralPath $DockerProviderDir
    try {
        Invoke-Native go install, .
    }
    finally {
        Pop-Location
    }
    Write-Host "Installed both providers into $(Get-GoBin)." -ForegroundColor Green
}

# Validates and plans every root config under stacks/. Each stack's dev.tfrc (gitignored) is
# rendered from its committed dev.tfrc.tmpl, with @GOBIN@ replaced by Get-GoBin, so the
# dev_overrides point at the binaries Install just built and no terraform init runs.
# Never applies. Opt-in: not part of the default task.
task Validate Install, {
    $stacks = @(Get-ChildItem -LiteralPath stacks -Directory -ErrorAction SilentlyContinue)
    if (-not $stacks) {
        Write-Host 'No stacks/ directories; nothing to validate.' -ForegroundColor Yellow
        return
    }
    $tf = Resolve-Terraform
    $goBin = (Get-GoBin) -replace '\\', '/'
    $savedRc = $env:TF_CLI_CONFIG_FILE
    try {
        foreach ($stack in $stacks) {
            $tmpl = Join-Path $stack.FullName 'dev.tfrc.tmpl'
            if (-not (Test-Path -LiteralPath $tmpl -PathType Leaf)) {
                throw "$($stack.Name): dev.tfrc.tmpl not found at $tmpl"
            }
            $rc = Join-Path $stack.FullName 'dev.tfrc'
            (Get-Content -LiteralPath $tmpl -Raw).Replace('@GOBIN@', $goBin) |
                Set-Content -LiteralPath $rc -Encoding ascii -NoNewline
            $env:TF_CLI_CONFIG_FILE = $rc
            Write-Host "== $($stack.Name)" -ForegroundColor Cyan
            $chdir = "-chdir=$($stack.FullName)"
            Invoke-Native $tf $chdir, validate
            Invoke-Native $tf $chdir, plan, '-input=false', '-lock=false'
        }
    }
    finally {
        if ($null -eq $savedRc) { Remove-Item Env:TF_CLI_CONFIG_FILE -ErrorAction SilentlyContinue } else { $env:TF_CLI_CONFIG_FILE = $savedRc }
    }
}

# Regenerates docs/ (never edited by hand), validates it, and renders the agent skill
# .claude/skills/ansible-provider/SKILL.md from it. tfplugindocs runs the terraform it finds on
# PATH (Resolve-Terraform's, first) to read the schema.
task Docs {
    Use-Terraform {
        Invoke-Native go run, github.com/hashicorp/terraform-plugin-docs/cmd/tfplugindocs, generate, --provider-name, ansible
        Invoke-Native go run, github.com/hashicorp/terraform-plugin-docs/cmd/tfplugindocs, validate, --provider-name, ansible
        Invoke-Native go run, ./tools/genskill, -docs, docs, -out, .claude/skills/ansible-provider/SKILL.md
    }
}

# Acceptance tests (TF_ACC=1). They need a container engine (Docker). -Run is the go test -run
# pattern (default TestAcc). -E2EImage sets ANSIBLE_E2E_IMAGE for TestAccPlaybookRunE2EContainer,
# which skips without it.
task TestAcc {
    Use-Terraform {
        $savedImage = $env:ANSIBLE_E2E_IMAGE
        $env:TF_ACC = '1'
        if ($E2EImage) { $env:ANSIBLE_E2E_IMAGE = $E2EImage }
        try {
            $pattern = if ($Run) { $Run } else { 'TestAcc' }
            Invoke-Native go test, ./internal/provider/, -run, $pattern, -count=1, -v, -timeout, 60m
        }
        finally {
            Remove-Item Env:TF_ACC -ErrorAction SilentlyContinue
            if ($null -eq $savedImage) { Remove-Item Env:ANSIBLE_E2E_IMAGE -ErrorAction SilentlyContinue } else { $env:ANSIBLE_E2E_IMAGE = $savedImage }
        }
    }
}

# The env-gated tests, each one switchable with -Gate (default: all but SSH). They need Docker; EEBuild,
# E2E, Drift, Content and SSH also need network access. Every gate runs even when an earlier one
# fails, then the task throws with the list of failed gates. A gate that skips counts as failed:
# with its variable set, a skipped test means the gate did not run. Opt-in: not part of the default
# task. CI sets the same variables in the ee and acceptance jobs.
task Gated {
    $image = if ($E2EImage) { $E2EImage } else { $EEImageTag }
    $gates = [ordered]@{
        Exec    = @{ Env = @{ ANSIBLE_EXEC_DOCKER_TEST = '1' }; Pkg = './internal/exec/container/'; Run = ''; Skip = 'TestDockerRegistryAuth' }
        Runner  = @{ Env = @{ ANSIBLE_RUNNER_DOCKER_TEST = '1' }; Pkg = './internal/runner/stream/'; Run = 'Docker' }
        EEBuild = @{ Env = @{ ANSIBLE_EE_BUILD = '1' }; Pkg = './internal/provider/'; Run = 'TestExecutionEnvironmentDockerBuild' }
        E2E     = @{ Env = @{ ANSIBLE_ACC_E2E = '1'; TF_ACC = '1' }; Pkg = './internal/provider/'; Run = 'TestAccEndToEndBuildRunReadBack' }
        Content = @{ Env = @{ CONTENT_NETWORK = '1' }; Pkg = './internal/content/'; Run = 'TestNetwork' }
        Drift   = @{ Env = @{ ANSIBLE_BUILDER_DRIFT = '1' }; Pkg = './internal/builder/'; Run = 'TestDrift' }
        Registry = @{ Env = @{ ANSIBLE_EXEC_REGISTRY_TEST = '1' }; Pkg = './internal/exec/container/'; Run = 'TestDockerRegistryAuth' }
        SSH     = @{ Env = @{ ANSIBLE_ACC_SSH = '1'; ANSIBLE_E2E_IMAGE = $image }; Pkg = './internal/provider/'; Run = 'TestAccSSHTargetsE2E' }
    }
    # A list, not an array: Use-Terraform runs the body in a child scope, where += would only change a copy.
    $failed = [System.Collections.Generic.List[string]]::new()
    if ($LogPath) {
        $LogPath = [IO.Path]::GetFullPath($LogPath, (Get-Location).ProviderPath)
        $logDir = Split-Path -Parent $LogPath
        if (-not (Test-Path -LiteralPath $logDir)) { New-Item -ItemType Directory -Path $logDir | Out-Null }
        Set-Content -LiteralPath $LogPath -Value $null -Encoding utf8 -NoNewline
    }
    Use-Terraform {
        foreach ($name in $gates.Keys | Where-Object { $Gate -contains $_ }) {
            $why = Invoke-GatedGate -Name $name -Gate $gates[$name] -LogPath $LogPath
            if ($why) { $failed.Add($why) }
        }
    }
    if ($LogPath) { Write-Host "go test output written to $LogPath" }
    if ($failed.Count) { throw "gated tests failed: $($failed -join ', ')" }
    Write-Host "gated tests pass: $($Gate -join ', ')." -ForegroundColor Green
}

# Runs a native command with a hard timeout, output captured to $LogPath. A timeout kills the whole
# process tree (go run starts gremlins as a child) and counts as a failure. Returns Exit, TimedOut.
function Invoke-Timed {
    param([string]$File, [string[]]$ArgumentList, [int]$TimeoutMinutes, [string]$LogPath)
    $errPath = "$LogPath.err"
    $p = Start-Process -FilePath $File -ArgumentList $ArgumentList -NoNewWindow -PassThru `
        -RedirectStandardOutput $LogPath -RedirectStandardError $errPath
    $null = $p.Handle   # keep the handle so ExitCode is readable after exit
    $timedOut = -not $p.WaitForExit($TimeoutMinutes * 60 * 1000)
    if ($timedOut) {
        if ($IsWindows) { & taskkill /PID $p.Id /T /F *> $null } else { Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue }
        $p.WaitForExit()
    }
    foreach ($f in $LogPath, $errPath) { if (Test-Path -LiteralPath $f) { Get-Content -LiteralPath $f | Out-Host } }
    [pscustomobject]@{ Exit = $(if ($timedOut) { -1 } else { $p.ExitCode }); TimedOut = $timedOut }
}

# Mutation testing with gremlins (2 workers) over each -Package. Per package: first a baseline
# `go test` with the Exec and Runner Docker gates set (needs a reachable Docker engine). If the
# baseline is green, gremlins runs gated, so container.go is covered. If it is red, gremlins would
# die at its own coverage step, so the package is mutated ungated instead and the Docker-backed
# code shows up as "not covered" (a loud warning says so). Each baseline has a hard -MutationTimeoutMinutes limit and each gremlins run a hard
# -GremlinsTimeoutMinutes limit (default: the baseline's); a timeout is a failure. When gremlins exits non-zero its own output is printed above the
# failure line, and a missing result file names its cause. Efficacy is killed / (killed + lived),
# as gremlins reports it. Every package is mutated even when an earlier one falls short, the
# survivors are listed. Before the first package the task removes test worker containers
# (tfansible.root_run_id exec-test-* or cancel-test-*) older than -StaleMinutes, and after each
# package (in a finally, so also on failure or timeout) it removes those created since the task
# started or older than -StaleMinutes, and prints them; a sweep failure fails the task with its
# reason. The task throws when any package is under -MinEfficacy (default 70)
# or has no covered mutant. Slow: minutes per package. Opt-in: not part of the default task.
#
# -Changed restricts each package to the non-test Go files changed since -Base (tools/mutation/Mutation.ps1):
# gremlins gets every other file of the package as --exclude-files (-E), the one file filter v0.7.0
# has. Coverage and each mutant's test run still use the package's whole test suite, so the saving
# is in the number of mutants, not in the cost of one. A package with no changed file is reported
# and skipped (no baseline, no gremlins) and counts as passing; a changed file with no covered mutant
# still fails the gate, as it does without the switch.
task Mutation {
    docker version --format '{{.Server.Version}}' *> $null
    $dockerUp = ($LASTEXITCODE -eq 0)
    if (-not $dockerUp) {
        Write-Warning 'docker version failed: every package is mutated ungated, Docker-backed code is not covered.'
    }
    $gremlinsTimeout = Resolve-GremlinsTimeout -GremlinsTimeoutMinutes $GremlinsTimeoutMinutes -BaselineTimeoutMinutes $MutationTimeoutMinutes
    $outDir = Join-Path ([IO.Path]::GetTempPath()) "gremlins-$PID"
    New-Item -ItemType Directory -Force -Path $outDir | Out-Null
    $gateEnv = @{ ANSIBLE_EXEC_DOCKER_TEST = '1'; ANSIBLE_RUNNER_DOCKER_TEST = '1' }
    $saved = @{}
    foreach ($k in $gateEnv.Keys) { $saved[$k] = [Environment]::GetEnvironmentVariable($k) }
    function Set-Gates([bool]$On) {
        foreach ($k in $gateEnv.Keys) { [Environment]::SetEnvironmentVariable($k, $(if ($On) { $gateEnv[$k] } else { $null })) }
    }
    # Worker containers the mutated tests leave behind when gremlins kills a test mid-run: see
    # tools/sweep/Sweep.ps1. Containers from a run that died are removed first (older than
    # -StaleMinutes, so a parallel run's live containers stay), then the IDs are snapshotted; each
    # package's sweep removes the matches that are not in the snapshot or are stale. A sweep that
    # cannot look (docker or its output failed) fails the task; it never reports clean.
    $containersBefore = @()
    if ($dockerUp) {
        Remove-TestContainers -Before $null -MaxAgeMinutes $StaleMinutes
        $containersBefore = @(Get-TestContainer | ForEach-Object Id)
    }
    else { Write-Warning 'sweep skipped: docker is not reachable.' }
    # Lists, not arrays: Use-Terraform runs the body in a child scope, where += would only change a copy.
    $rows = [System.Collections.Generic.List[object]]::new()
    $failed = [System.Collections.Generic.List[string]]::new()
    $skipped = [System.Collections.Generic.List[string]]::new()
    $mutBase = if ($Changed) { Resolve-MutationBase -Base $Base } else { '' }
    if ($Changed) { Write-Host "mutation -Changed: files changed since $mutBase" -ForegroundColor Cyan }
    try {
        Use-Terraform {
            foreach ($pkg in $Package) {
                try {
                    $excludePattern = $null
                    if ($Changed) {
                        $changedFiles = @(Get-ChangedGoFile -Base $mutBase -Package $pkg)
                        if (-not $changedFiles) {
                            Write-Host "== mutation ${pkg}: no non-test Go file changed since $mutBase; nothing to mutate, gremlins not run." -ForegroundColor Cyan
                            $skipped.Add($pkg)
                            continue
                        }
                        Write-Host "== mutation ${pkg}: restricted to $($changedFiles.Count) changed file(s): $($changedFiles -join ', ')" -ForegroundColor Cyan
                        $excludePattern = Get-MutationExcludePattern -PackageDir (Join-Path $PSScriptRoot ($pkg -replace '^\./', '')) -Changed $changedFiles
                    }
                    $slug = ($pkg -replace '[^A-Za-z0-9]+', '-').Trim('-')
                    $json = Join-Path $outDir "$slug.json"
                    $gated = $false
                    if ($dockerUp) {
                        Write-Host "== baseline $pkg (gates set)" -ForegroundColor Cyan
                        Set-Gates $true
                        $base = Invoke-Timed -File 'go' -ArgumentList @('test', "$pkg/...", '-count=1') -TimeoutMinutes $MutationTimeoutMinutes -LogPath (Join-Path $outDir "$slug-baseline.log")
                        if ($base.Exit -eq 0) {
                            $gated = $true
                        }
                        else {
                            $why = if ($base.TimedOut) { "timed out after $MutationTimeoutMinutes min" } else { "exit $($base.Exit)" }
                            Write-Warning "gated baseline for $pkg failed ($why); gremlins would abort at its coverage step. Mutating $pkg UNGATED: Docker-backed code is reported as not covered."
                        }
                    }
                    Set-Gates $gated
                    Write-Host "== mutation $pkg (workers 2, min efficacy $MinEfficacy%, $(if ($gated) { 'gated' } else { 'ungated' }), timeout $gremlinsTimeout min)" -ForegroundColor Cyan
                    $gremlinsArgs = @('run', $Gremlins, 'unleash', $pkg, '--workers', '2', '-o', $json)
                    if ($excludePattern) { $gremlinsArgs += @('-E', $excludePattern) }
                    $g = Invoke-Timed -File 'go' -ArgumentList $gremlinsArgs -TimeoutMinutes $gremlinsTimeout -LogPath (Join-Path $outDir "$slug-gremlins.log")
                    if ($g.TimedOut) {
                        $failed.Add("$pkg (gremlins timed out after $gremlinsTimeout min)")
                        continue
                    }
                    if ($g.Exit -ne 0) {
                        $failed.Add("$pkg (gremlins exit $($g.Exit); its output is above and in $outDir\$slug-gremlins.log)")
                        continue
                    }
                    if (-not (Test-Path -LiteralPath $json -PathType Leaf)) {
                        $failed.Add("$pkg (gremlins exited 0 but wrote no result file; it prints no result for a package without mutants)")
                        continue
                    }
                    $r = Get-Content -LiteralPath $json -Raw | ConvertFrom-Json
                    $survivors = @($r.files | ForEach-Object { $f = $_.file_name; $_.mutations | Where-Object status -eq 'LIVED' | ForEach-Object { "$f`:$($_.line):$($_.column) $($_.type)" } })
                    $rows.Add([pscustomobject]@{
                        Package = $pkg; Mode = $(if ($gated) { 'gated' } else { 'ungated' }); Killed = $r.mutants_killed; Lived = $r.mutants_lived
                        NotCovered = $r.mutants_not_covered; Efficacy = [math]::Round($r.test_efficacy, 2)
                    })
                    foreach ($s in $survivors) { Write-Host "  survivor: $s" -ForegroundColor Yellow }
                    if (($r.mutants_killed + $r.mutants_lived) -eq 0) {
                        $failed.Add("$pkg (no covered mutant)")
                    }
                    elseif ($r.test_efficacy -lt $MinEfficacy) {
                        $failed.Add("$pkg ($([math]::Round($r.test_efficacy, 2))% < $MinEfficacy%)")
                    }
                }
                finally {
                    if ($dockerUp) {
                        try { Remove-TestContainers -Before $containersBefore -MaxAgeMinutes $StaleMinutes }
                        catch { $failed.Add("sweep after $pkg could not finish: $($_.Exception.Message)") }
                    }
                }
            }
        }
    }
    finally {
        foreach ($k in $saved.Keys) { [Environment]::SetEnvironmentVariable($k, $saved[$k]) }
    }
    $rows | Format-Table -AutoSize | Out-Host
    Write-Host "gremlins result files: $outDir"
    if ($failed.Count) { throw "mutation efficacy gate failed: $($failed -join ', ')" }
    if ($skipped.Count) { Write-Host "mutation -Changed: no changed non-test Go file, gremlins not run, for: $($skipped -join ', ')." -ForegroundColor Green }
    if ($rows.Count) { Write-Host "mutation efficacy is at least $MinEfficacy% for: $(@($rows | ForEach-Object Package) -join ', ')." -ForegroundColor Green }
}

# Lists the test worker containers (worker label, any root run id) with their root run id, age and
# whether Sweep would remove them (older than -StaleMinutes). Fails if docker or its output fails.
task Containers {
    $now = [DateTimeOffset]::UtcNow
    $all = @(Get-TestContainer)
    $stale = @(Select-SweepTarget -Container $all -AgeOnly -Now $now -MaxAgeMinutes $StaleMinutes | ForEach-Object Id)
    if (-not $all) { Write-Host 'containers: no worker containers.'; return }
    $all | ForEach-Object {
        [pscustomobject]@{
            Id = $_.Id.Substring(0, 12); RootRunId = $_.Root
            AgeMinutes = [math]::Round(($now - $_.Created).TotalMinutes, 1)
            TestContainer = [bool]($_.Root -match $SweepRootPattern)
            Sweep = $stale -contains $_.Id
        }
    } | Format-Table -AutoSize | Out-Host
}

# Removes test worker containers (root run id exec-test-* or cancel-test-*) older than -StaleMinutes
# (-StaleMinutes 0 removes all). Never touches other containers. Fails if it could not look.
task Sweep {
    Remove-TestContainers -Before $null -MaxAgeMinutes $StaleMinutes
}

# Pester 5 tests of tools/sweep/Sweep.ps1 and tools/gated/Gated.ps1; they need no Docker.
task ScriptTest {
    Invoke-Native pwsh '-NoProfile', '-File', (Join-Path $PSScriptRoot 'tools' 'sweep' 'run-tests.ps1')
}

# Builds the test EE image for TestAccPlaybookRunE2EContainer from
# internal/lineage/plugin/testee/Containerfile, with internal/lineage as the build context and the
# tfansible.harness collection as the BuildKit named context `harness` (outside internal/lineage;
# the Containerfile copies it with COPY --from=harness). The version pins are ARGs in the
# Containerfile. Opt-in: TestAcc does not depend on it; pass the tag
# to TestAcc -E2EImage.
task EEImage {
    Invoke-Native docker build, -f, internal/lineage/plugin/testee/Containerfile, --build-context, harness=collections/ansible_collections/tfansible/harness, -t, $EEImageTag, internal/lineage
    $id = docker image inspect --format '{{.Id}}' $EEImageTag
    if ($LASTEXITCODE -ne 0) { throw "docker image inspect $EEImageTag failed with exit code $LASTEXITCODE" }
    Write-Host "Built $EEImageTag ($id). Run: Invoke-Build TestAcc -E2EImage $EEImageTag" -ForegroundColor Green
}

# Unit tests and the smoke playbook for the tfansible.harness collection, inside the test EE image
# ($EEImageTag; build it with EEImage). The collection source is mounted read-only, so no
# __pycache__ lands in the repository and the run tests the source, not the copy baked into the
# image. ansible-test is not run: it downloads its requirements. Opt-in: not part of the default task.
task Harness {
    $src = (Resolve-Path -LiteralPath collections/ansible_collections/tfansible/harness).Path
    $mount = "${src}:/c/ansible_collections/tfansible/harness:ro"
    $common = @('run', '--rm', '-e', 'PYTHONDONTWRITEBYTECODE=1', '-v', $mount, '-w', '/tmp')
    Invoke-Native docker ($common + @('-e', 'PYTHONPATH=/c', '--entrypoint', 'python', $EEImageTag,
            '-m', 'unittest', '-v', 'ansible_collections.tfansible.harness.tests.unit.plugins.action.test_spawn'))
    Invoke-Native docker ($common + @('-e', 'ANSIBLE_COLLECTIONS_PATH=/c', '--entrypoint', 'ansible-playbook', $EEImageTag,
            '/c/ansible_collections/tfansible/harness/tests/smoke/spawn.yml'))
    Write-Host "tfansible.harness: unit tests and smoke playbook pass in $EEImageTag." -ForegroundColor Green
}

task . Build, Lint, Test, ScriptTest
