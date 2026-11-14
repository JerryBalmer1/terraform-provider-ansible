<#
Experiment 03: how does OpenTofu treat a provider whose schema has actions and list resources?

Builds the throwaway provider in .\provider (resource with identity, list resource, data source,
ephemeral resource, action), installs it two ways, and runs every given binary (tofu and, as a
control, terraform) against three root modules:

  noaction   resource + data source + ephemeral, no action block
  withaction the same plus an action block and a terraform_data action_trigger
  query      noaction plus things.tfquery.hcl with a list block

Install modes:
  mirror     provider_installation { filesystem_mirror { path = <mirror> } }, then `init`
             (the path a registry user takes: the binary is installed into .terraform/)
  dev        provider_installation { dev_overrides { ... } direct {} } (no install)

Commands per (binary, mode, module): init, validate, plan, providers schema -json, and
  noaction:   apply -auto-approve, destroy -auto-approve
  withaction: apply -auto-approve -invoke=action.exp03_ping.p
  query:      query
Each command's combined output goes to <WorkRoot>\<tool>-<version>\<mode>\<module>\<cmd>.txt.

Usage (pwsh 7):
  ./run.ps1 -Binary C:\path\tofu.exe, C:\path\terraform.exe [-WorkRoot $env:TEMP\exp03]
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory)] [string[]] $Binary,
    [string] $WorkRoot = (Join-Path ([IO.Path]::GetTempPath()) 'exp03')
)
$ErrorActionPreference = 'Stop'

# A private hostname keeps tofu (registry.opentofu.org) and terraform (registry.terraform.io)
# on the same address and away from any registry.
$addr = 'example.local/jerrybalmer1/exp03'
$ver = '0.0.1'

New-Item -ItemType Directory -Force $WorkRoot | Out-Null
$devDir = Join-Path $WorkRoot 'dev-plugin'
$mirror = Join-Path $WorkRoot 'mirror'
$mirrorPkg = Join-Path $mirror "$addr/$ver/windows_amd64"
New-Item -ItemType Directory -Force $devDir, $mirrorPkg | Out-Null
# The root go.work does not list this module, so build it with GOWORK=off; restored below.
$savedGoWork = $env:GOWORK
Push-Location (Join-Path $PSScriptRoot 'provider')
try {
    $env:GOWORK = 'off'
    go build -o (Join-Path $devDir 'terraform-provider-exp03.exe') .
    if ($LASTEXITCODE -ne 0) { throw 'go build failed' }
    Copy-Item (Join-Path $devDir 'terraform-provider-exp03.exe') (Join-Path $mirrorPkg "terraform-provider-exp03_v$ver.exe") -Force
}
finally {
    Pop-Location
    if ($null -eq $savedGoWork) { Remove-Item Env:GOWORK -ErrorAction SilentlyContinue } else { $env:GOWORK = $savedGoWork }
}

$rcs = @{
    mirror = @"
provider_installation {
  filesystem_mirror {
    path    = "$($mirror -replace '\\', '/')"
    include = ["example.local/*/*"]
  }
  direct {
    exclude = ["example.local/*/*"]
  }
}
"@
    dev    = @"
provider_installation {
  dev_overrides {
    "$addr" = "$($devDir -replace '\\', '/')"
  }
  direct {}
}
"@
}

$base = @"
terraform {
  required_providers {
    exp03 = { source = "$addr" }
  }
}
provider "exp03" {}

resource "exp03_thing" "a" {
  name = "alpha"
}

data "exp03_echo" "e" {
  in = exp03_thing.a.name
}

ephemeral "exp03_token" "t" {}

output "echo" {
  value = data.exp03_echo.e.out
}
"@
$actionTf = @"

action "exp03_ping" "p" {
  config {
    message = "hi"
  }
}

resource "terraform_data" "trigger" {
  input = "x"
  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.exp03_ping.p]
    }
  }
}
"@
$queryHcl = @"
list "exp03_thing" "all" {
  provider = exp03
  config {
    prefix = ""
  }
}
"@

$env:TF_IN_AUTOMATION = '1'
$env:CHECKPOINT_DISABLE = '1'
$summary = foreach ($bin in $Binary) {
    $tool = [IO.Path]::GetFileNameWithoutExtension($bin)
    $v = ((& $bin version -json | Out-String) | ConvertFrom-Json)
    $tv = if ($v.terraform_version) { $v.terraform_version } else { $v.opentofu_version }
    foreach ($mode in 'mirror', 'dev') {
        $rc = Join-Path $WorkRoot "$mode.rc"
        $rcs[$mode] | Set-Content -LiteralPath $rc -Encoding ascii
        $env:TF_CLI_CONFIG_FILE = $rc
        $env:TOFU_CLI_CONFIG_FILE = $rc
        foreach ($module in 'noaction', 'withaction', 'query') {
            $dir = Join-Path $WorkRoot "$tool-$tv/$mode/$module"
            if (Test-Path $dir) { Remove-Item -Recurse -Force $dir }
            New-Item -ItemType Directory -Force $dir | Out-Null
            $tf = if ($module -eq 'withaction') { $base + $actionTf } else { $base }
            $tf | Set-Content -LiteralPath (Join-Path $dir 'main.tf') -Encoding ascii
            if ($module -eq 'query') { $queryHcl | Set-Content -LiteralPath (Join-Path $dir 'things.tfquery.hcl') -Encoding ascii }
            $cmds = [ordered]@{
                init     = @('init', '-input=false', '-no-color')
                validate = @('validate', '-no-color')
                plan     = @('plan', '-input=false', '-no-color')
                schema   = @('providers', 'schema', '-json')
            }
            switch ($module) {
                'noaction' { $cmds.apply = @('apply', '-input=false', '-no-color', '-auto-approve'); $cmds.destroy = @('destroy', '-input=false', '-no-color', '-auto-approve') }
                'withaction' { $cmds.invoke = @('apply', '-input=false', '-no-color', '-auto-approve', '-invoke=action.exp03_ping.p') }
                'query' { $cmds.query = @('query', '-no-color') }
            }
            foreach ($name in $cmds.Keys) {
                $out = Join-Path $dir "$name.txt"
                Push-Location $dir
                try { & $bin @($cmds[$name]) *> $out; $code = $LASTEXITCODE } finally { Pop-Location }
                $note = ''
                if ($name -eq 'schema' -and $code -eq 0) {
                    try {
                        $j = Get-Content -LiteralPath $out -Raw | ConvertFrom-Json
                        $ps = $j.provider_schemas.PSObject.Properties | Where-Object Name -like '*exp03' | Select-Object -First 1
                        if ($ps) { $note = 'keys: ' + (($ps.Value.PSObject.Properties.Name | Sort-Object) -join ',') }
                    }
                    catch { $note = "json parse failed: $_" }
                }
                elseif ($code -ne 0) {
                    $note = ((Get-Content -LiteralPath $out | Where-Object { $_ -match 'Error' } | Select-Object -First 3) -join ' | ')
                }
                [pscustomobject]@{ tool = "$tool $tv"; mode = $mode; module = $module; cmd = $name; exit = $code; note = $note }
                Write-Host ("{0,-16} {1,-6} {2,-10} {3,-8} exit={4} {5}" -f "$tool $tv", $mode, $module, $name, $code, $note)
            }
        }
    }
}
Remove-Item Env:TF_CLI_CONFIG_FILE, Env:TOFU_CLI_CONFIG_FILE -ErrorAction SilentlyContinue
$summary | Export-Csv -NoTypeInformation -LiteralPath (Join-Path $WorkRoot 'results.csv')
