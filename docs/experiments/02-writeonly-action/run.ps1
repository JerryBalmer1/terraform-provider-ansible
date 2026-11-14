<#
Experiment 02: does WriteOnly on an action attribute keep the value out of plan and state?

Builds the throwaway provider in .\provider and, for every terraform binary and every variant
(strict, bypass, normalonly, ephnormal; see Get-Config below), runs two scenarios in a fresh
directory each:

  trigger  terraform plan -out=tfplan (TF_LOG=trace), terraform show -json tfplan, terraform apply tfplan
           (TF_LOG=trace). The actions run from a terraform_data lifecycle action_trigger (after_create).
  invoke   terraform plan -invoke=action.exp02_secret.lit -out=tfplan, show -json, apply tfplan, then
           terraform apply -auto-approve -invoke=action.exp02_secret.lit (all TF_LOG=trace).

Then it searches every artifact for four marker strings, as raw bytes and as base64:
  WO-LIT   the literal given to the WriteOnly attribute `secret`
  WO-EPH   an ephemeral input variable given to `secret`
  N-LIT    the literal given to the normal attribute `normal`
  N-EPH    the literal given to `normal` in the second action
Artifacts: the saved plan file (zip, searched entry by entry), terraform show -json output, the state
file, stdout of every command, and the trace logs. The provider writes lengths and sha256s of what it
received to proof.txt, which proves the values arrived.

Usage (pwsh 7):
  ./run.ps1 -Terraform C:\path\tf1167\terraform.exe, C:\path\terraform.exe [-WorkRoot $env:TEMP\exp02]
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory)] [string[]] $Terraform,
    [string] $WorkRoot = (Join-Path ([IO.Path]::GetTempPath()) 'exp02'),
    [string[]] $Variants = @('strict', 'bypass', 'normalonly', 'ephnormal')
)
$ErrorActionPreference = 'Stop'

$markers = [ordered]@{
    'WO-LIT' = 'WOSECRET-LITERAL-7f3a91'
    'WO-EPH' = 'WOSECRET-EPHVAR-2b8c44'
    'N-LIT'  = 'NORMALVALUE-LITERAL-9c1b07'
    'N-EPH'  = 'NORMALVALUE-SECOND-4d2e55'
}

New-Item -ItemType Directory -Force $WorkRoot | Out-Null
$pluginDir = Join-Path $WorkRoot 'plugins'
New-Item -ItemType Directory -Force $pluginDir | Out-Null
# The root go.work does not list this module, so build it with GOWORK=off; restored below.
$savedGoWork = $env:GOWORK
Push-Location (Join-Path $PSScriptRoot 'provider')
try {
    $env:GOWORK = 'off'
    go build -o (Join-Path $pluginDir 'terraform-provider-exp02.exe') .
    if ($LASTEXITCODE -ne 0) { throw 'go build failed' }
}
finally {
    Pop-Location
    if ($null -eq $savedGoWork) { Remove-Item Env:GOWORK -ErrorAction SilentlyContinue } else { $env:GOWORK = $savedGoWork }
}

$rc = Join-Path $WorkRoot 'terraform.rc'
@"
provider_installation {
  dev_overrides {
    "jerrybalmer1/exp02" = "$($pluginDir -replace '\\', '/')"
  }
  direct {}
}
"@ | Set-Content -LiteralPath $rc -Encoding ascii
$env:TF_CLI_CONFIG_FILE = $rc
$env:TF_IN_AUTOMATION = '1'
$env:CHECKPOINT_DISABLE = '1'
$env:TF_VAR_eph = $markers['WO-EPH']

# Variants:
#   strict      the provider as built: WriteOnly `secret` set in both actions
#   bypass      same config; the provider (EXP02_BYPASS=1) drops the framework's
#               "WriteOnly Attribute Not Allowed" diagnostic so Terraform core's handling shows
#   normalonly  `secret` left unset: is the plain `normal` attribute in the plan file?
#   ephnormal   the ephemeral variable given to the plain `normal` attribute
function Get-Config {
    param([string] $Variant)
    $lit = if ($Variant -eq 'normalonly') { '' } else { "    secret = `"$($markers['WO-LIT'])`"`n" }
    $eph = if ($Variant -eq 'normalonly') { '' } else { "    secret = var.eph`n" }
    $n2 = if ($Variant -eq 'ephnormal') { 'var.eph' } else { "`"$($markers['N-EPH'])`"" }
    if ($Variant -eq 'ephnormal') { $eph = '' }
    @"
terraform {
  required_providers {
    exp02 = { source = "jerrybalmer1/exp02" }
  }
}
provider "exp02" {}

variable "eph" {
  type      = string
  ephemeral = true
}

action "exp02_secret" "lit" {
  config {
$lit    normal = "$($markers['N-LIT'])"
  }
}

action "exp02_secret" "eph" {
  config {
$eph    normal = $n2
  }
}

resource "terraform_data" "t" {
  input = "x"
  lifecycle {
    action_trigger {
      events  = [after_create, after_update]
      actions = [action.exp02_secret.lit, action.exp02_secret.eph]
    }
  }
}
"@
}

# Every needle as raw text and as base64 of the bare value (protobuf/JSON logs may base64 bytes).
function Find-Markers {
    param([string] $Name, [byte[]] $Bytes)
    $text = [Text.Encoding]::Latin1.GetString($Bytes)
    foreach ($k in $markers.Keys) {
        $v = $markers[$k]
        $b64 = [Convert]::ToBase64String([Text.Encoding]::ASCII.GetBytes($v)).TrimEnd('=')
        $raw = ([regex]::Matches($text, [regex]::Escape($v))).Count
        $enc = ([regex]::Matches($text, [regex]::Escape($b64.Substring(0, $b64.Length - 2)))).Count
        if ($raw -or $enc) {
            [pscustomobject]@{ artifact = $Name; marker = $k; raw_hits = $raw; base64_hits = $enc }
        }
    }
}

function Search-Artifact {
    param([string] $Path, [string] $Label)
    if (-not (Test-Path -LiteralPath $Path)) { return }
    $bytes = [IO.File]::ReadAllBytes($Path)
    $hits = @(Find-Markers -Name $Label -Bytes $bytes)
    # A saved plan is a zip: search inside each entry too (entries may be compressed).
    if ($bytes.Length -gt 4 -and $bytes[0] -eq 0x50 -and $bytes[1] -eq 0x4b) {
        Add-Type -AssemblyName System.IO.Compression
        $zip = [IO.Compression.ZipFile]::OpenRead($Path)
        try {
            foreach ($e in $zip.Entries) {
                $ms = [IO.MemoryStream]::new()
                $s = $e.Open(); $s.CopyTo($ms); $s.Dispose()
                $hits += @(Find-Markers -Name "$Label!$($e.FullName)" -Bytes $ms.ToArray())
            }
        }
        finally { $zip.Dispose() }
    }
    if (-not $hits) { [pscustomobject]@{ artifact = $Label; marker = '(none)'; raw_hits = 0; base64_hits = 0 } }
    else { $hits }
}

function Invoke-Tf {
    param([string] $Tf, [string] $Dir, [string] $Name, [string[]] $TfArgs, [switch] $Trace)
    $out = Join-Path $Dir "$Name.stdout.txt"
    if ($Trace) { $env:TF_LOG = 'trace'; $env:TF_LOG_PATH = Join-Path $Dir "$Name.trace.log" }
    Push-Location $Dir
    try { & $Tf @TfArgs *> $out; $code = $LASTEXITCODE }
    finally {
        Pop-Location
        Remove-Item Env:TF_LOG, Env:TF_LOG_PATH -ErrorAction SilentlyContinue
    }
    Write-Host ("  {0,-22} exit={1}" -f $Name, $code)
    if ($code -ne 0) { Get-Content $out | Select-Object -Last 30 | ForEach-Object { Write-Host "    $_" } }
    $code
}

$all = foreach ($tf in $Terraform) {
    $ver = ((& $tf version -json | Out-String) | ConvertFrom-Json).terraform_version
    foreach ($variant in $Variants) {
        if ($variant -eq 'bypass') { $env:EXP02_BYPASS = '1' } else { Remove-Item Env:EXP02_BYPASS -ErrorAction SilentlyContinue }
        foreach ($scenario in 'trigger', 'invoke') {
            $dir = Join-Path $WorkRoot (Join-Path $ver (Join-Path $variant $scenario))
            if (Test-Path $dir) { Remove-Item -Recurse -Force $dir }
            New-Item -ItemType Directory -Force $dir | Out-Null
            Get-Config $variant | Set-Content -LiteralPath (Join-Path $dir 'main.tf') -Encoding ascii
            $env:EXP02_PROOF = Join-Path $dir 'proof.txt'
            Write-Host "== terraform $ver, $variant, $scenario"
            if ($scenario -eq 'trigger') {
                $null = Invoke-Tf $tf $dir 'plan' @('plan', '-input=false', '-no-color', '-out=tfplan') -Trace
                $null = Invoke-Tf $tf $dir 'show-plan' @('show', '-json', '-no-color', 'tfplan')
                $null = Invoke-Tf $tf $dir 'apply' @('apply', '-input=false', '-no-color', 'tfplan') -Trace
            }
            else {
                $null = Invoke-Tf $tf $dir 'plan' @('plan', '-input=false', '-no-color', '-invoke=action.exp02_secret.lit', '-out=tfplan') -Trace
                $null = Invoke-Tf $tf $dir 'show-plan' @('show', '-json', '-no-color', 'tfplan')
                $null = Invoke-Tf $tf $dir 'apply' @('apply', '-input=false', '-no-color', 'tfplan') -Trace
                $null = Invoke-Tf $tf $dir 'apply-direct' @('apply', '-input=false', '-no-color', '-auto-approve', '-invoke=action.exp02_secret.lit') -Trace
            }
            $null = Invoke-Tf $tf $dir 'show-state' @('show', '-json', '-no-color')
            Get-ChildItem $dir -File | Where-Object Name -ne 'main.tf' | ForEach-Object {
                Search-Artifact -Path $_.FullName -Label $_.Name | ForEach-Object {
                    $_ | Add-Member -NotePropertyName terraform -NotePropertyValue $ver -PassThru |
                        Add-Member -NotePropertyName variant -NotePropertyValue $variant -PassThru |
                        Add-Member -NotePropertyName scenario -NotePropertyValue $scenario -PassThru
                }
            }
        }
    }
}
Remove-Item Env:EXP02_BYPASS -ErrorAction SilentlyContinue
$all | Export-Csv -NoTypeInformation -LiteralPath (Join-Path $WorkRoot 'results.csv')
$all | Format-Table terraform, variant, scenario, artifact, marker, raw_hits, base64_hits -AutoSize | Out-String -Width 250
