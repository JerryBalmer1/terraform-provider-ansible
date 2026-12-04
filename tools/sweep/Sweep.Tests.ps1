# Pester 5 tests for Sweep.ps1. No Docker: inspect output is made up and Invoke-Docker is mocked.
# Run through `Invoke-Build ScriptTest`.

BeforeAll {
    . (Join-Path $PSScriptRoot 'Sweep.ps1')

    $script:Now = [DateTimeOffset]::Parse('2026-12-03T10:00:00Z')
    $script:Worker = $SweepWorkerLabel
    $script:Root = $SweepRootLabel

    # One docker inspect entry. $AgeMin is minutes before $Now; $Labels null means no labels at all.
    function New-Entry([string]$Id, [double]$AgeMin, [hashtable]$Labels) {
        $created = $script:Now.AddMinutes(-$AgeMin).UtcDateTime.ToString("yyyy-MM-dd'T'HH:mm:ss.fffffff'00Z'")
        @{ Id = $Id; Created = $created; Config = @{ Labels = $Labels } }
    }
    function New-Labels([string]$RootId, [bool]$IsWorker = $true) {
        $l = @{ $script:Root = $RootId }
        if ($IsWorker) { $l[$script:Worker] = 'true' }
        $l
    }
    function ConvertTo-InspectJson($Entries) { ConvertTo-Json -InputObject @($Entries) -Depth 6 -Compress }
    function Get-Targets($Entries, [string[]]$Before = @(), [switch]$AgeOnly) {
        $c = @(ConvertFrom-DockerInspect -Json (ConvertTo-InspectJson $Entries))
        @(Select-SweepTarget -Container $c -Before $Before -AgeOnly:$AgeOnly -Now $script:Now -MaxAgeMinutes 30 | ForEach-Object Id)
    }
}

Describe 'Select-SweepTarget' {
    It 'removes a match created after the start' {
        $e = New-Entry 'aaa' 5 (New-Labels 'exec-test-1')
        Get-Targets @($e) -Before @() | Should -Be @('aaa')
    }
    It 'keeps a match that is in the snapshot and younger than 30 minutes' {
        $e = New-Entry 'bbb' 5 (New-Labels 'cancel-test-2')
        Get-Targets @($e) -Before @('bbb') | Should -BeNullOrEmpty
    }
    It 'removes a match older than 30 minutes even when it is in the snapshot' {
        $e = New-Entry 'ccc' 31 (New-Labels 'exec-test-3')
        Get-Targets @($e) -Before @('ccc') | Should -Be @('ccc')
    }
    It 'keeps a match of exactly 30 minutes (the limit is "more than")' {
        $e = New-Entry 'ddd' 30 (New-Labels 'exec-test-4')
        Get-Targets @($e) -Before @('ddd') | Should -BeNullOrEmpty
    }
    It 'keeps a worker-labelled container with another root run id, however old' {
        $e = New-Entry 'eee' 600 (New-Labels 'real-run-5')
        Get-Targets @($e) -Before @() | Should -BeNullOrEmpty
    }
    It 'never touches a container without the worker label' {
        $e1 = New-Entry 'fff' 600 (New-Labels 'exec-test-6' $false)
        $e2 = New-Entry 'ggg' 600 $null
        Get-Targets @($e1, $e2) -Before @() | Should -BeNullOrEmpty
    }
    It 'with -AgeOnly removes only old matches, so a young new container survives' {
        $young = New-Entry 'hhh' 5 (New-Labels 'exec-test-7')
        $old = New-Entry 'iii' 45 (New-Labels 'exec-test-8')
        Get-Targets @($young, $old) -AgeOnly | Should -Be @('iii')
    }
    It 'picks only the right ones out of a mixed list' {
        $es = @(
            (New-Entry 'n1' 1 (New-Labels 'exec-test-a')),
            (New-Entry 'k1' 1 (New-Labels 'exec-test-b')),
            (New-Entry 'x1' 1 (New-Labels 'other')),
            (New-Entry 'w1' 1 (New-Labels 'exec-test-c' $false)))
        Get-Targets $es -Before @('k1') | Should -Be @('n1')
    }
}

Describe 'ConvertFrom-DockerInspect' {
    It 'fails on text that is not JSON' {
        { ConvertFrom-DockerInspect -Json 'Error: template parsing error' } | Should -Throw '*not valid JSON*'
    }
    It 'fails on empty output' {
        { ConvertFrom-DockerInspect -Json '' } | Should -Throw
    }
    It 'fails when the JSON is not an array of containers' {
        { ConvertFrom-DockerInspect -Json '{"Id":"a"}' } | Should -Throw
    }
    It 'fails when an entry has no Id or Config' {
        { ConvertFrom-DockerInspect -Json '[{"Created":"2026-12-03T09:00:00Z"}]' } | Should -Throw
    }
    It 'fails when Created does not parse' {
        { ConvertFrom-DockerInspect -Json '[{"Id":"a","Created":"yesterday","Config":{"Labels":null}}]' } | Should -Throw
    }
    It 'reads Id, age, worker flag and root run id' {
        $c = @(ConvertFrom-DockerInspect -Json (ConvertTo-InspectJson @(New-Entry 'abc' 10 (New-Labels 'exec-test-z'))))
        $c.Count | Should -Be 1
        $c[0].Id | Should -Be 'abc'
        $c[0].Root | Should -Be 'exec-test-z'
        $c[0].Worker | Should -BeTrue
        ($script:Now - $c[0].Created).TotalMinutes | Should -BeGreaterThan 9.9
        ($script:Now - $c[0].Created).TotalMinutes | Should -BeLessThan 10.1
    }
}

Describe 'Get-TestContainer' {
    It 'fails when docker ps fails' {
        Mock Invoke-Docker { [pscustomobject]@{ Exit = 1; Output = @(); Error = @('Cannot connect to the Docker daemon') } }
        { Get-TestContainer } | Should -Throw '*docker ps*Cannot connect*'
    }
    It 'fails when docker inspect fails' {
        Mock Invoke-Docker {
            if ($Arguments[0] -eq 'ps') { [pscustomobject]@{ Exit = 0; Output = @('abc'); Error = @() } }
            else { [pscustomobject]@{ Exit = 1; Output = @(); Error = @('Error: No such object: abc') } }
        }
        { Get-TestContainer } | Should -Throw '*docker inspect*No such object*'
    }
    It 'fails when docker inspect output does not parse' {
        Mock Invoke-Docker {
            if ($Arguments[0] -eq 'ps') { [pscustomobject]@{ Exit = 0; Output = @('abc'); Error = @() } }
            else { [pscustomobject]@{ Exit = 0; Output = @('{{ mangled'); Error = @() } }
        }
        { Get-TestContainer } | Should -Throw
    }
    It 'fails when inspect returns fewer containers than ps listed' {
        Mock Invoke-Docker {
            if ($Arguments[0] -eq 'ps') { [pscustomobject]@{ Exit = 0; Output = @('abc', 'def'); Error = @() } }
            else { [pscustomobject]@{ Exit = 0; Output = @(ConvertTo-InspectJson @(New-Entry 'abc' 1 (New-Labels 'exec-test-1'))); Error = @() } }
        }
        { Get-TestContainer } | Should -Throw '*2*1*'
    }
    It 'returns nothing, without error, when there are no worker containers' {
        Mock Invoke-Docker { [pscustomobject]@{ Exit = 0; Output = @(); Error = @() } }
        @(Get-TestContainer).Count | Should -Be 0
    }
}

Describe 'Remove-TestContainers' {
    It 'does not print the clean message when it could not look' {
        Mock Invoke-Docker { [pscustomobject]@{ Exit = 1; Output = @(); Error = @('boom') } }
        $out = $null
        { $out = Remove-TestContainers -Before @() 6>&1 } | Should -Throw
        ($out | Out-String) | Should -Not -Match 'no leftover'
    }
    It 'prints the clean message when it looked and found nothing' {
        Mock Invoke-Docker { [pscustomobject]@{ Exit = 0; Output = @(); Error = @() } }
        (Remove-TestContainers -Before @() 6>&1 | Out-String) | Should -Match 'no leftover test containers'
    }
    It 'removes the matching container and keeps the others' {
        $script:removed = @()
        Mock Invoke-Docker {
            switch ($Arguments[0]) {
                'ps' { [pscustomobject]@{ Exit = 0; Output = @('new1', 'kept1'); Error = @() } }
                'inspect' { [pscustomobject]@{ Exit = 0; Error = @(); Output = @(ConvertTo-InspectJson @((New-Entry 'new1' 1 (New-Labels 'exec-test-1')), (New-Entry 'kept1' 1 (New-Labels 'exec-test-2')))) } }
                'rm' { $script:removed += $Arguments[-1]; [pscustomobject]@{ Exit = 0; Output = @(); Error = @() } }
            }
        }
        Remove-TestContainers -Before @('kept1') -Now $script:Now 6>$null
        $script:removed | Should -Be @('new1')
    }
    It 'fails when docker rm fails' {
        Mock Invoke-Docker {
            switch ($Arguments[0]) {
                'ps' { [pscustomobject]@{ Exit = 0; Output = @('new1'); Error = @() } }
                'inspect' { [pscustomobject]@{ Exit = 0; Error = @(); Output = @(ConvertTo-InspectJson @(New-Entry 'new1' 1 (New-Labels 'exec-test-1'))) } }
                'rm' { [pscustomobject]@{ Exit = 1; Output = @(); Error = @('permission denied') } }
            }
        }
        { Remove-TestContainers -Before @() -Now $script:Now 6>$null } | Should -Throw '*permission denied*'
    }
}

Describe 'Resolve-GremlinsTimeout' {
    It 'uses the gremlins limit when it is set' {
        Resolve-GremlinsTimeout -GremlinsTimeoutMinutes 90 -BaselineTimeoutMinutes 20 | Should -Be 90
    }
    It 'falls back to the baseline limit at 0' {
        Resolve-GremlinsTimeout -GremlinsTimeoutMinutes 0 -BaselineTimeoutMinutes 20 | Should -Be 20
    }
    It 'can be lower than the baseline limit' {
        Resolve-GremlinsTimeout -GremlinsTimeoutMinutes 5 -BaselineTimeoutMinutes 20 | Should -Be 5
    }
    It 'throws when both are 0' {
        { Resolve-GremlinsTimeout -GremlinsTimeoutMinutes 0 -BaselineTimeoutMinutes 0 } | Should -Throw '*above 0*'
    }
}
