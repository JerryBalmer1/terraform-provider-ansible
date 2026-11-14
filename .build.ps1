# Invoke-Build tasks for Windows, where make is not installed: the same commands as the
# GNUmakefile targets build, lint, test, docs and testacc. Adapted from terraform-provider-gns3.
# InvokeBuild must already be installed (Install-Module InvokeBuild -Scope CurrentUser); this
# script never installs anything when it is loaded.
[CmdletBinding()]
param()

# Same pin as the GNUmakefile and CI.
$GolangciLint = 'github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0'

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

# Unit tests. terraform-plugin-testing gets the binary Resolve-Terraform finds.
task Test {
    Use-Terraform { Invoke-Native go test, ./..., -count=1, -timeout, 10m }
}

task Lint {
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

# Validates and plans every root config under stacks/. Each stack carries its own dev.tfrc
# (dev_overrides for the locally built providers), so no terraform init runs. Never applies.
task Validate {
    $stacks = @(Get-ChildItem -LiteralPath stacks -Directory -ErrorAction SilentlyContinue)
    if (-not $stacks) {
        Write-Host 'No stacks/ directories; nothing to validate.' -ForegroundColor Yellow
        return
    }
    $tf = Resolve-Terraform
    $savedRc = $env:TF_CLI_CONFIG_FILE
    try {
        foreach ($stack in $stacks) {
            $rc = Join-Path $stack.FullName 'dev.tfrc'
            if (-not (Test-Path -LiteralPath $rc -PathType Leaf)) {
                throw "$($stack.Name): dev.tfrc not found at $rc"
            }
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

# Acceptance tests (TF_ACC=1). They need a container engine (Docker) and an EE image.
task TestAcc {
    Use-Terraform {
        $env:TF_ACC = '1'
        try {
            Invoke-Native go test, ./internal/provider/, -run, TestAcc, -count=1, -v, -timeout, 60m
        }
        finally {
            Remove-Item Env:TF_ACC -ErrorAction SilentlyContinue
        }
    }
}

task . Build, Lint, Test, Validate
