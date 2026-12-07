# One gate of `Invoke-Build Gated`, dot-sourced by .build.ps1 and by Gated.Tests.ps1. It lives here
# so Pester can test the verdict logic (exit code, skip detection) and the -LogPath file without
# Docker or go.

# Runs `go` with the arguments and streams each output line (stdout and stderr, as strings) down the
# pipeline. The last object is [pscustomobject]@{ GoExit = <exit code> }. A seam for the tests.
function Invoke-GoTest {
    param([string[]]$Arguments)
    & go @Arguments 2>&1 | ForEach-Object { "$_" }
    [pscustomobject]@{ GoExit = $LASTEXITCODE }
}

# Runs one gate: sets its environment variables, runs go test, restores the variables. Every line
# goes to the console as it arrives and, when -LogPath is set, to that file too, after a header line
# naming the gate ("== gate <Name> (<variables>)"; several gates share one file). Returns $null when
# the gate passed, else the text for the task's list of failed gates: "<Name> (exit <n>)" for a
# non-zero exit, "<Name> (skipped: ...)" when the exit was 0 but a test skipped (with its variable
# set, a skipped test means the gate did not run). The verdict does not depend on -LogPath.
# $Gate is a hashtable: Env (name -> value), Pkg, Run (may be empty) and Skip (may be absent).
function Invoke-GatedGate {
    param(
        [Parameter(Mandatory)][string]$Name,
        [Parameter(Mandatory)][hashtable]$Gate,
        [string]$LogPath = ''
    )
    $header = "== gate $Name ($(($Gate.Env.Keys | Sort-Object) -join ', '))"
    Write-Host $header -ForegroundColor Cyan
    if ($LogPath) { Add-Content -LiteralPath $LogPath -Value $header -Encoding utf8 }

    $saved = @{}
    foreach ($k in $Gate.Env.Keys) {
        $saved[$k] = [Environment]::GetEnvironmentVariable($k)
        [Environment]::SetEnvironmentVariable($k, $Gate.Env[$k])
    }
    try {
        $goArgs = @('test', $Gate.Pkg, '-count=1', '-v', '-timeout', '60m')
        if ($Gate.Run) { $goArgs += @('-run', $Gate.Run) }
        # The Exec gate leaves out the Registry test: without its own variable it would skip, and a skip fails a gate.
        if ($Gate.Skip) { $goArgs += @('-skip', $Gate.Skip) }

        $lines = [System.Collections.Generic.List[string]]::new()
        $exit = $null
        Invoke-GoTest -Arguments $goArgs | ForEach-Object {
            if ($_ -isnot [string]) {
                if ($_.PSObject.Properties['GoExit']) { $exit = $_.GoExit }
                return
            }
            $lines.Add($_)
            Write-Host $_
            if ($LogPath) { Add-Content -LiteralPath $LogPath -Value $_ -Encoding utf8 }
        }
        if ($null -eq $exit) { return "$Name (no exit code from go test)" }
        if ($exit -ne 0) { return "$Name (exit $exit)" }
        $skipped = @($lines | Where-Object { $_ -match '^\s*--- SKIP' })
        if ($skipped) { return "$Name (skipped: $((($skipped | ForEach-Object { $_.Trim() }) -join '; ')))" }
        return $null
    }
    finally {
        foreach ($k in $saved.Keys) { [Environment]::SetEnvironmentVariable($k, $saved[$k]) }
    }
}
