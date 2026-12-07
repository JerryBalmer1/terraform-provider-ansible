param([string[]]$Path = @(
        (Join-Path $PSScriptRoot 'Sweep.Tests.ps1'),
        (Join-Path $PSScriptRoot '..' 'gated' 'Gated.Tests.ps1'),
        (Join-Path $PSScriptRoot '..' 'mutation' 'Mutation.Tests.ps1')))
Import-Module Pester -MinimumVersion 5.0 -ErrorAction Stop
$r = Invoke-Pester -Path $Path -PassThru -Output Detailed
exit $(if ($r.FailedCount -or $r.Result -ne 'Passed') { 1 } else { 0 })
