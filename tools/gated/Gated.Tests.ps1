# Pester 5 tests for Gated.ps1. No Docker and no go: Invoke-GoTest is mocked.
# Run through `Invoke-Build ScriptTest`.

BeforeAll {
    . (Join-Path $PSScriptRoot 'Gated.ps1')

    $script:Gate = @{ Env = @{ GATED_TEST_VAR = 'on' }; Pkg = './x/'; Run = 'TestX' }
    # What Invoke-GoTest yields: lines, then the exit object.
    function New-GoOutput([string[]]$Lines, [int]$Exit) { @($Lines) + [pscustomobject]@{ GoExit = $Exit } }
}

Describe 'Invoke-GatedGate verdict' {
    It 'passes (returns nothing) on exit 0 with only PASS lines' {
        Mock Invoke-GoTest { New-GoOutput @('--- PASS: TestX (0.01s)', 'ok  	x	0.1s') 0 }
        Invoke-GatedGate -Name 'X' -Gate $script:Gate 6>$null | Should -BeNullOrEmpty
    }
    It 'fails with the exit code on a non-zero exit' {
        Mock Invoke-GoTest { New-GoOutput @('--- FAIL: TestX (0.01s)', 'FAIL') 1 }
        Invoke-GatedGate -Name 'X' -Gate $script:Gate 6>$null | Should -Be 'X (exit 1)'
    }
    It 'fails when exit is 0 but a test skipped, and names the skipped test' {
        Mock Invoke-GoTest { New-GoOutput @('--- PASS: TestA (0.01s)', '    --- SKIP: TestB (0.00s)') 0 }
        Invoke-GatedGate -Name 'X' -Gate $script:Gate 6>$null | Should -Be 'X (skipped: --- SKIP: TestB (0.00s))'
    }
    It 'fails when go test gives no exit code' {
        Mock Invoke-GoTest { '--- PASS: TestX (0.01s)' }
        Invoke-GatedGate -Name 'X' -Gate $script:Gate 6>$null | Should -Be 'X (no exit code from go test)'
    }
    It 'passes the package, -run and -skip to go test' {
        Mock Invoke-GoTest { New-GoOutput @() 0 }
        $g = @{ Env = @{ A = '1' }; Pkg = './p/'; Run = 'TestR'; Skip = 'TestS' }
        Invoke-GatedGate -Name 'X' -Gate $g 6>$null
        Should -Invoke Invoke-GoTest -ParameterFilter {
            ($Arguments -join ' ') -eq 'test ./p/ -count=1 -v -timeout 60m -run TestR -skip TestS'
        }
    }
    It 'sets the gate variables for go test and restores them afterwards' {
        $env:GATED_TEST_VAR = 'before'
        try {
            Mock Invoke-GoTest { New-GoOutput @("seen=$env:GATED_TEST_VAR") 0 }
            $out = Invoke-GatedGate -Name 'X' -Gate $script:Gate 6>&1
            ($out | Out-String) | Should -Match 'seen=on'
            $env:GATED_TEST_VAR | Should -Be 'before'
        }
        finally { Remove-Item Env:GATED_TEST_VAR -ErrorAction SilentlyContinue }
    }
}

Describe 'Invoke-GatedGate -LogPath' {
    # A fresh directory per test: $TestDrive is shared by the tests of a Describe.
    BeforeEach {
        $script:Dir = Join-Path $TestDrive ([guid]::NewGuid().ToString('N'))
        New-Item -ItemType Directory -Path $script:Dir | Out-Null
        $script:Log = Join-Path $script:Dir 'gated.log'
    }

    It 'writes a header and every go test line to the file' {
        Mock Invoke-GoTest { New-GoOutput @('--- PASS: TestX (0.01s)', 'ok  	x	0.1s') 0 }
        Invoke-GatedGate -Name 'X' -Gate $script:Gate -LogPath $script:Log 6>$null
        Get-Content -LiteralPath $script:Log | Should -Be @('== gate X (GATED_TEST_VAR)', '--- PASS: TestX (0.01s)', 'ok  	x	0.1s')
    }
    It 'writes no file when -LogPath is not set' {
        Mock Invoke-GoTest { New-GoOutput @('--- PASS: TestX (0.01s)') 0 }
        Invoke-GatedGate -Name 'X' -Gate $script:Gate 6>$null
        Test-Path -LiteralPath $script:Log | Should -BeFalse
        Get-ChildItem -LiteralPath $script:Dir -Recurse -File | Should -BeNullOrEmpty
    }
    It 'keeps each gate''s output under its own header when two gates share the file' {
        Mock Invoke-GoTest { New-GoOutput @('line-for-' + $Arguments[1]) 0 }
        Invoke-GatedGate -Name 'A' -Gate @{ Env = @{ VA = '1' }; Pkg = './a/' } -LogPath $script:Log 6>$null
        Invoke-GatedGate -Name 'B' -Gate @{ Env = @{ VB = '1' }; Pkg = './b/' } -LogPath $script:Log 6>$null
        Get-Content -LiteralPath $script:Log | Should -Be @('== gate A (VA)', 'line-for-./a/', '== gate B (VB)', 'line-for-./b/')
    }
    It 'gives the same verdict with and without -LogPath, for pass, fail and skip' {
        foreach ($case in @(
                @{ Lines = @('--- PASS: TestX (0s)'); Exit = 0 },
                @{ Lines = @('--- FAIL: TestX (0s)'); Exit = 1 },
                @{ Lines = @('--- SKIP: TestX (0s)'); Exit = 0 })) {
            $script:Case = $case
            Mock Invoke-GoTest { New-GoOutput $script:Case.Lines $script:Case.Exit }
            $without = Invoke-GatedGate -Name 'X' -Gate $script:Gate 6>$null
            $with = Invoke-GatedGate -Name 'X' -Gate $script:Gate -LogPath $script:Log 6>$null
            $with | Should -Be $without
        }
    }
    It 'logs a failing gate and still reports it as failed' {
        Mock Invoke-GoTest { New-GoOutput @('--- FAIL: TestX (0.01s)', 'FAIL') 1 }
        Invoke-GatedGate -Name 'X' -Gate $script:Gate -LogPath $script:Log 6>$null | Should -Be 'X (exit 1)'
        Get-Content -LiteralPath $script:Log | Should -Contain '--- FAIL: TestX (0.01s)'
    }
}

Describe 'the Gated task with -LogPath' {
    # Runs the real task against a stub `go` first on PATH, so no test or Docker is needed.
    BeforeAll {
        $script:Stub = Join-Path $TestDrive 'stub'
        New-Item -ItemType Directory -Path $script:Stub | Out-Null
        if ($IsWindows) {
            Set-Content -LiteralPath (Join-Path $script:Stub 'go.cmd') -Value "@echo off`r`necho --- PASS: TestStub (0.00s)`r`nexit /b %STUB_EXIT%"
        }
        else {
            $p = Join-Path $script:Stub 'go'
            Set-Content -LiteralPath $p -Value "#!/bin/sh`necho '--- PASS: TestStub (0.00s)'`nexit `${STUB_EXIT:-0}"
            chmod +x $p
        }
        $script:Build = Join-Path $PSScriptRoot '..' '..' '.build.ps1'
        function Invoke-StubbedGated([int]$Exit, [string[]]$ExtraArgs) {
            $env:STUB_EXIT = "$Exit"
            $savedPath = $env:PATH
            $env:PATH = $script:Stub + [IO.Path]::PathSeparator + $env:PATH
            try {
                $o = & pwsh -NoProfile -Command "Invoke-Build Gated -File '$($script:Build)' -Gate Runner $($ExtraArgs -join ' ')" *>&1 | Out-String
                [pscustomobject]@{ Exit = $LASTEXITCODE; Output = $o }
            }
            finally { $env:PATH = $savedPath; Remove-Item Env:STUB_EXIT -ErrorAction SilentlyContinue }
        }
    }
    It 'writes the file and passes when go test passes' -Skip:(-not (Get-Command Invoke-Build -ErrorAction SilentlyContinue)) {
        $log = Join-Path $TestDrive 'task-pass.log'
        $r = Invoke-StubbedGated 0 @('-LogPath', "'$log'")
        $r.Exit | Should -Be 0
        Get-Content -LiteralPath $log | Should -Contain '--- PASS: TestStub (0.00s)'
        Get-Content -LiteralPath $log | Should -Contain '== gate Runner (ANSIBLE_RUNNER_DOCKER_TEST)'
    }
    It 'still fails the task when the gate fails' -Skip:(-not (Get-Command Invoke-Build -ErrorAction SilentlyContinue)) {
        $log = Join-Path $TestDrive 'task-fail.log'
        $r = Invoke-StubbedGated 1 @('-LogPath', "'$log'")
        $r.Exit | Should -Not -Be 0
        $r.Output | Should -Match 'gated tests failed: Runner \(exit 1\)'
        Get-Content -LiteralPath $log | Should -Contain '--- PASS: TestStub (0.00s)'
    }
    It 'writes nothing without -LogPath' -Skip:(-not (Get-Command Invoke-Build -ErrorAction SilentlyContinue)) {
        $r = Invoke-StubbedGated 0 @()
        $r.Exit | Should -Be 0
        $r.Output | Should -Not -Match 'go test output written'
    }
}
