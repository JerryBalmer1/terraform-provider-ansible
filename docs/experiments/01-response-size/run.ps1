<#
Experiment 01: does Terraform core cap a provider response at 4 MB?

Builds the throwaway provider in .\provider, points a scratch CLI config at it with
dev_overrides, and for every (terraform binary, size) pair runs:
  ds      terraform plan                      data "exp01_blob" read at plan time (ReadDataSource response)
  apply   terraform apply -auto-approve       resource "exp01_blob" create (ApplyResourceChange response)
  refresh terraform plan                      ReadResource: prior state sent to the provider and echoed back,
                                              after Terraform reads the state file
  action  terraform apply -invoke=...         one SendProgress message of N bytes (InvokeAction stream)
  destroy terraform destroy -auto-approve

Usage (pwsh 7):
  ./run.ps1 -Terraform C:\path\tf1167\terraform.exe, C:\path\terraform.exe [-SizesMiB 1,2,3.9] [-WorkRoot $env:TEMP\exp01]

Results go to <WorkRoot>\results.csv and one log per step under <WorkRoot>\<version>\<size>\.
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory)] [string[]] $Terraform,
    [double[]] $SizesMiB = @(1, 2, 3.9, 4, 4.1, 8, 16, 64),
    [string] $WorkRoot = (Join-Path ([IO.Path]::GetTempPath()) 'exp01'),
    [string[]] $Steps = @('ds', 'apply', 'refresh', 'action', 'destroy')
)
$ErrorActionPreference = 'Stop'

New-Item -ItemType Directory -Force $WorkRoot | Out-Null
$pluginDir = Join-Path $WorkRoot 'plugins'
New-Item -ItemType Directory -Force $pluginDir | Out-Null
# The root go.work does not list this module, so build it with GOWORK=off; restored below.
$savedGoWork = $env:GOWORK
Push-Location (Join-Path $PSScriptRoot 'provider')
try {
    $env:GOWORK = 'off'
    go build -o (Join-Path $pluginDir 'terraform-provider-exp01.exe') .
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
    "jerrybalmer1/exp01" = "$($pluginDir -replace '\\', '/')"
  }
  direct {}
}
"@ | Set-Content -LiteralPath $rc -Encoding ascii
$env:TF_CLI_CONFIG_FILE = $rc
$env:TF_IN_AUTOMATION = '1'
$env:CHECKPOINT_DISABLE = '1'

$results = foreach ($tf in $Terraform) {
    $ver = ((& $tf version -json | Out-String) | ConvertFrom-Json).terraform_version
    foreach ($mib in $SizesMiB) {
        $bytes = [long][math]::Round($mib * 1048576)
        $dir = Join-Path $WorkRoot (Join-Path $ver "$mib")
        if (Test-Path $dir) { Remove-Item -Recurse -Force $dir }
        New-Item -ItemType Directory -Force $dir | Out-Null
        @"
terraform {
  required_providers {
    exp01 = { source = "jerrybalmer1/exp01" }
  }
}
provider "exp01" {}

data "exp01_blob" "d" {
  size = $bytes
}

resource "exp01_blob" "r" {
  size = $bytes
}

action "exp01_progress" "p" {
  config {
    size = $bytes
  }
}
"@ | Set-Content -LiteralPath (Join-Path $dir 'main.tf') -Encoding ascii

        foreach ($step in $Steps) {
            $tfArgs = switch ($step) {
                'ds' { @('plan', '-input=false', '-no-color', '-target=data.exp01_blob.d') }
                'apply' { @('apply', '-input=false', '-no-color', '-auto-approve', '-target=exp01_blob.r') }
                'refresh' { @('plan', '-input=false', '-no-color', '-target=exp01_blob.r', '-detailed-exitcode') }
                'action' { @('apply', '-input=false', '-no-color', '-auto-approve', '-invoke=action.exp01_progress.p') }
                'destroy' { @('destroy', '-input=false', '-no-color', '-auto-approve') }
            }
            $log = Join-Path $dir "$step.log"
            $sw = [Diagnostics.Stopwatch]::StartNew()
            Push-Location $dir
            try { & $tf @tfArgs *> $log; $code = $LASTEXITCODE } finally { Pop-Location }
            $sw.Stop()
            $logLen = (Get-Item $log).Length
            # The first error block, without the N-byte payload if Terraform echoes it.
            $err = (Select-String -LiteralPath $log -Pattern '^(Error|│ Error|\s*Error:)' -Context 0, 6 | Select-Object -First 1 |
                ForEach-Object { (@($_.Line) + $_.Context.PostContext) -join ' | ' })
            if ($err -and $err.Length -gt 600) { $err = $err.Substring(0, 600) + '...' }
            $state = Join-Path $dir 'terraform.tfstate'
            [pscustomobject]@{
                terraform  = $ver
                mib        = $mib
                bytes      = $bytes
                step       = $step
                exit       = $code
                seconds    = [math]::Round($sw.Elapsed.TotalSeconds, 1)
                log_bytes  = $logLen
                state_bytes = if (Test-Path $state) { (Get-Item $state).Length } else { 0 }
                error      = $err
            }
            Write-Host ("{0} {1,5} MiB {2,-8} exit={3} {4}s log={5} {6}" -f $ver, $mib, $step, $code, [math]::Round($sw.Elapsed.TotalSeconds, 1), $logLen, $err)
        }
        # Keep the logs, drop the big files.
        Get-ChildItem $dir -Filter 'terraform.tfstate*' | Remove-Item -Force
    }
}
$results | Export-Csv -NoTypeInformation -LiteralPath (Join-Path $WorkRoot 'results.csv')
$results | Format-Table terraform, mib, bytes, step, exit, seconds, log_bytes, state_bytes -AutoSize
