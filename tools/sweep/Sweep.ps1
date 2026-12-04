# Sweep of leaked test worker containers, dot-sourced by .build.ps1 (Mutation, Containers and Sweep
# tasks) and by Sweep.Tests.ps1. The tests give the engine random container names, so the sweep goes
# by label: every worker carries $SweepWorkerLabel, and the tests set tfansible.root_run_id to
# exec-test-<hex> (testRunID in internal/exec/container/container_test.go) or cancel-test-<hex>.
# Docker's label filter cannot match a prefix, so the root run id is matched here.
#
# The sweep never reports "clean" unless it looked: every docker call is checked, inspect output is
# parsed strictly, and any failure throws with the reason.

$SweepWorkerLabel = 'io.github.jerrybalmer1.terraform-provider-ansible.worker'
$SweepRootLabel = 'tfansible.root_run_id'
$SweepRootPattern = '^(exec|cancel)-test-'

# Runs docker and returns Exit, Output (stdout lines) and Error (stderr lines). A seam for the tests.
function Invoke-Docker {
    param([string[]]$Arguments)
    $all = @(& docker @Arguments 2>&1)
    $code = $LASTEXITCODE
    [pscustomobject]@{
        Exit   = $code
        Output = @($all | Where-Object { $_ -isnot [System.Management.Automation.ErrorRecord] } | ForEach-Object { "$_" })
        Error  = @($all | Where-Object { $_ -is [System.Management.Automation.ErrorRecord] } | ForEach-Object { "$_" })
    }
}

# Parses `docker inspect <ids>` output (a JSON array, no --format template, so no quoting to mangle)
# into Id, Created (DateTimeOffset), Worker (bool) and Root (string). Throws on anything unexpected.
function ConvertFrom-DockerInspect {
    param([Parameter(Mandatory)][AllowEmptyString()][string]$Json)
    try { $items = $Json | ConvertFrom-Json -NoEnumerate -ErrorAction Stop }
    catch { throw "docker inspect output is not valid JSON: $($_.Exception.Message)" }
    if ($null -eq $items -or $items -isnot [array]) {
        throw 'docker inspect output is not a JSON array of containers.'
    }
    foreach ($i in $items) {
        if (-not $i.Id -or $null -eq $i.Config -or -not $i.Created) {
            throw 'docker inspect entry lacks Id, Created or Config.'
        }
        $created = $i.Created
        if ($created -is [datetime]) { $created = [DateTimeOffset]$created.ToUniversalTime() }
        else {
            # Docker prints nanoseconds; .NET parses at most 7 fractional digits.
            $s = [string]$created -replace '(\.\d{7})\d+', '$1'
            $out = [DateTimeOffset]::MinValue
            if (-not [DateTimeOffset]::TryParse($s, [Globalization.CultureInfo]::InvariantCulture, [Globalization.DateTimeStyles]::AssumeUniversal, [ref]$out)) {
                throw "docker inspect Created '$created' does not parse as a time."
            }
            $created = $out
        }
        $labels = $i.Config.Labels
        $worker = $false; $root = $null
        if ($null -ne $labels) {
            $names = @($labels.PSObject.Properties.Name)
            $worker = $names -contains $SweepWorkerLabel
            if ($names -contains $SweepRootLabel) { $root = [string]$labels.$SweepRootLabel }
        }
        [pscustomobject]@{ Id = [string]$i.Id; Created = $created; Worker = $worker; Root = $root }
    }
}

# Which containers to remove. Only worker-labelled containers whose root run id is exec-test-* or
# cancel-test-* are ever candidates. A candidate is removed when it is older than MaxAgeMinutes, or
# (unless -AgeOnly) when it is not in the -Before snapshot taken at the start of the run.
function Select-SweepTarget {
    param(
        [object[]]$Container = @(),
        [string[]]$Before = @(),
        [switch]$AgeOnly,
        [datetimeoffset]$Now = [DateTimeOffset]::UtcNow,
        [double]$MaxAgeMinutes = 30
    )
    foreach ($c in $Container) {
        if (-not $c.Worker -or $c.Root -notmatch $SweepRootPattern) { continue }
        $old = ($Now - $c.Created).TotalMinutes -gt $MaxAgeMinutes
        if ($old -or (-not $AgeOnly -and $Before -notcontains $c.Id)) { $c }
    }
}

# Every worker-labelled container (running or not) as parsed inspect records.
function Get-TestContainer {
    $ps = Invoke-Docker -Arguments @('ps', '-a', '-q', '--no-trunc', '--filter', "label=$SweepWorkerLabel")
    if ($ps.Exit -ne 0) { throw "docker ps failed (exit $($ps.Exit)): $($ps.Error -join ' ')" }
    $ids = @($ps.Output | Where-Object { $_ })
    if (-not $ids) { return @() }
    $in = Invoke-Docker -Arguments (@('inspect') + $ids)
    if ($in.Exit -ne 0) { throw "docker inspect failed (exit $($in.Exit)): $($in.Error -join ' ')" }
    $parsed = @(ConvertFrom-DockerInspect -Json ($in.Output -join "`n"))
    if ($parsed.Count -ne $ids.Count) {
        throw "docker ps listed $($ids.Count) containers but docker inspect returned $($parsed.Count)."
    }
    $parsed
}

# Removes what Select-SweepTarget picks and prints each removal. With -Before $null the sweep is
# age-only (start of a run: other runs' young containers are safe). Throws if it could not look or
# a removal failed.
function Remove-TestContainers {
    param(
        [AllowNull()][string[]]$Before,
        [datetimeoffset]$Now = [DateTimeOffset]::UtcNow,
        [double]$MaxAgeMinutes = 30
    )
    $age = ($null -eq $Before)
    $targets = @(Select-SweepTarget -Container @(Get-TestContainer) -Before @($Before) -AgeOnly:$age -Now $Now -MaxAgeMinutes $MaxAgeMinutes)
    if (-not $targets) { Write-Host 'sweep: no leftover test containers.'; return }
    foreach ($t in $targets) {
        $rm = Invoke-Docker -Arguments @('rm', '-f', '-v', $t.Id)
        if ($rm.Exit -ne 0) { throw "docker rm $($t.Id.Substring(0, [Math]::Min(12, $t.Id.Length))) failed (exit $($rm.Exit)): $($rm.Error -join ' ')" }
        Write-Host "sweep: removed $($t.Id.Substring(0, [Math]::Min(12, $t.Id.Length))) ($SweepRootLabel=$($t.Root))"
    }
}

# The hard limit, in minutes, for one gremlins run: -GremlinsTimeoutMinutes when it is above 0,
# else the baseline's limit. Throws when neither gives a positive number.
function Resolve-GremlinsTimeout {
    param([int]$GremlinsTimeoutMinutes, [int]$BaselineTimeoutMinutes)
    $t = if ($GremlinsTimeoutMinutes -gt 0) { $GremlinsTimeoutMinutes } else { $BaselineTimeoutMinutes }
    if ($t -le 0) { throw "mutation timeout must be above 0 minutes (gremlins $GremlinsTimeoutMinutes, baseline $BaselineTimeoutMinutes)." }
    $t
}
