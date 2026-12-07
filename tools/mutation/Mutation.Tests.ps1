# Pester 5 tests for Mutation.ps1. No git repository and no gremlins: Invoke-GitText is mocked, and
# the package directory is a temporary tree. Run through `Invoke-Build ScriptTest`.

BeforeAll {
    . (Join-Path $PSScriptRoot 'Mutation.ps1')

    # A package tree: a.go, b.go, c_test.go and sub/d.go.
    function New-PackageTree {
        $dir = Join-Path $TestDrive 'pkg'
        New-Item -ItemType Directory -Force -Path (Join-Path $dir 'sub') | Out-Null
        foreach ($f in 'a.go', 'b.go', 'c_test.go', 'sub/d.go', 'sub/e_test.go') {
            Set-Content -LiteralPath (Join-Path $dir $f) -Value 'package x'
        }
        $dir
    }
}

Describe 'Resolve-MutationBase' {
    It 'uses -Base as given, without asking git' {
        Mock Invoke-GitText { throw 'git must not be called' }
        Resolve-MutationBase -Base 'abc123' | Should -Be 'abc123'
    }
    It 'is HEAD~1 on main' {
        Mock Invoke-GitText { 'main' } -ParameterFilter { $Arguments -contains 'rev-parse' }
        Resolve-MutationBase | Should -Be 'HEAD~1'
    }
    It 'is the merge base with origin/main on another branch' {
        Mock Invoke-GitText { 'feature/x' } -ParameterFilter { $Arguments -contains 'rev-parse' }
        Mock Invoke-GitText { 'deadbeef' } -ParameterFilter { $Arguments -contains 'merge-base' }
        Resolve-MutationBase | Should -Be 'deadbeef'
        Should -Invoke Invoke-GitText -ParameterFilter { ($Arguments -join ' ') -eq 'merge-base HEAD origin/main' }
    }
    It 'uses the merge base on a detached HEAD, as CI has' {
        Mock Invoke-GitText { 'HEAD' } -ParameterFilter { $Arguments -contains 'rev-parse' }
        Mock Invoke-GitText { 'cafe' } -ParameterFilter { $Arguments -contains 'merge-base' }
        Resolve-MutationBase | Should -Be 'cafe'
    }
}

Describe 'Get-ChangedGoFile' {
    It 'keeps non-test Go files under the package, relative to it, sorted and unique' {
        Mock Invoke-GitText {
            'internal/provider/b.go', 'internal/provider/a.go', 'internal/provider/a_test.go',
            'internal/provider/sub/d.go', 'internal/provider/notes.md', 'internal/provider2/z.go', 'other/x.go'
        } -ParameterFilter { $Arguments -contains 'diff' }
        Mock Invoke-GitText { 'internal/provider/a.go', 'internal/provider/new.go' } -ParameterFilter { $Arguments -contains 'ls-files' }
        Get-ChangedGoFile -Base 'B' -Package './internal/provider' | Should -Be @('a.go', 'b.go', 'new.go', 'sub/d.go')
    }
    It 'asks git for added, modified and renamed files since the base, and for untracked ones, in the package only' {
        Mock Invoke-GitText { @() }
        $null = Get-ChangedGoFile -Base 'B' -Package './internal/provider'
        Should -Invoke Invoke-GitText -ParameterFilter { ($Arguments -join ' ') -eq 'diff --name-only --diff-filter=AMR B -- internal/provider' }
        Should -Invoke Invoke-GitText -ParameterFilter { ($Arguments -join ' ') -eq 'ls-files --others --exclude-standard -- internal/provider' }
    }
    It 'returns nothing when only test files or other files changed' {
        Mock Invoke-GitText { 'internal/provider/a_test.go', 'internal/provider/README.md' } -ParameterFilter { $Arguments -contains 'diff' }
        Mock Invoke-GitText { @() } -ParameterFilter { $Arguments -contains 'ls-files' }
        @(Get-ChangedGoFile -Base 'B' -Package './internal/provider').Count | Should -Be 0
    }
    It 'accepts a package path with backslashes' {
        Mock Invoke-GitText { 'internal/exec/container/loopback.go' } -ParameterFilter { $Arguments -contains 'diff' }
        Mock Invoke-GitText { @() } -ParameterFilter { $Arguments -contains 'ls-files' }
        Get-ChangedGoFile -Base 'B' -Package '.\internal\exec' | Should -Be @('container/loopback.go')
    }
}

Describe 'Get-MutationExcludePattern' {
    It 'matches every non-test Go file except the changed ones' {
        $dir = New-PackageTree
        $pattern = Get-MutationExcludePattern -PackageDir $dir -Changed @('a.go')
        'b.go' | Should -Match $pattern
        'sub/d.go' | Should -Match $pattern
        'a.go' | Should -Not -Match $pattern
    }
    It 'anchors the match, so a longer name does not match a shorter excluded one' {
        $dir = New-PackageTree
        $pattern = Get-MutationExcludePattern -PackageDir $dir -Changed @('a.go')
        'xb.go' | Should -Not -Match $pattern
        'b.go.bak' | Should -Not -Match $pattern
    }
    It 'escapes the dots, so "bxgo" is not "b.go"' {
        $dir = New-PackageTree
        'bxgo' | Should -Not -Match (Get-MutationExcludePattern -PackageDir $dir -Changed @('a.go'))
    }
    It 'does not list test files (gremlins never mutates them)' {
        $dir = New-PackageTree
        $pattern = Get-MutationExcludePattern -PackageDir $dir -Changed @('a.go')
        $pattern | Should -Not -Match '_test'
    }
    It 'returns null when every file is changed' {
        $dir = New-PackageTree
        Get-MutationExcludePattern -PackageDir $dir -Changed @('a.go', 'b.go', 'sub/d.go') | Should -BeNullOrEmpty
    }
    It 'excludes everything when nothing is changed' {
        $dir = New-PackageTree
        $pattern = Get-MutationExcludePattern -PackageDir $dir -Changed @()
        foreach ($f in 'a.go', 'b.go', 'sub/d.go') { $f | Should -Match $pattern }
    }
}

Describe 'the no-changes case, as the Mutation task sees it' {
    It 'finds no changed file for a package, so the task has nothing to mutate' {
        Mock Invoke-GitText { @() }
        @(Get-ChangedGoFile -Base (Resolve-MutationBase -Base 'B') -Package './internal/provider').Count | Should -Be 0
    }
}
