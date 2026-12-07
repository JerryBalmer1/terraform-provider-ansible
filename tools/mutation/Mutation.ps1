# File selection for `Invoke-Build Mutation -Changed`: which non-test Go files of a package changed
# since a base ref, and the gremlins --exclude-files pattern that leaves only those files mutated.
# Kept apart from .build.ps1 so Pester can test it (tools/mutation/Mutation.Tests.ps1).
#
# gremlins v0.7.0 offers two relevant flags (`gremlins unleash --help`, internal/exclusion/rules.go,
# internal/diff/diff.go at that tag): --exclude-files, a list of regular expressions matched against
# each Go file's path relative to the package directory, slash-separated; and --diff <ref>, which
# limits mutation to changed LINES and treats an empty diff as "everything changed". The file filter
# is what is used here (--exclude-files), because the task is specified per file and because an empty
# --diff would silently mutate the whole package.

# Runs git and returns its output lines; throws with git's own message on a non-zero exit. Read-only
# commands only: the callers below use rev-parse, merge-base, diff and ls-files.
function Invoke-GitText {
    param([Parameter(Mandatory)] [string[]] $Arguments)
    $out = & git @Arguments 2>&1
    if ($LASTEXITCODE -ne 0) { throw "git $($Arguments -join ' ') failed with exit code ${LASTEXITCODE}: $($out -join ' ')" }
    @($out | ForEach-Object { "$_" })
}

# The ref changed files are measured against: -Base when given, else HEAD~1 on main, else the merge
# base of HEAD and origin/main. (On main the merge base is HEAD itself and would find nothing.)
function Resolve-MutationBase {
    param([string] $Base = '')
    if ($Base) { return $Base }
    $branch = (Invoke-GitText 'rev-parse', '--abbrev-ref', 'HEAD' | Select-Object -First 1).Trim()
    if ($branch -eq 'main') { return 'HEAD~1' }
    (Invoke-GitText 'merge-base', 'HEAD', 'origin/main' | Select-Object -First 1).Trim()
}

# The non-test .go files under -Package (a path relative to the repo root, such as ./internal/provider)
# that were added, modified or renamed since -Base, including uncommitted and untracked ones. Returned
# relative to the package directory with forward slashes, which is how gremlins names them.
function Get-ChangedGoFile {
    param(
        [Parameter(Mandatory)] [string] $Base,
        [Parameter(Mandatory)] [string] $Package
    )
    $dir = ($Package -replace '\\', '/' -replace '^\./', '').Trim('/')
    $lines = @(Invoke-GitText 'diff', '--name-only', '--diff-filter=AMR', $Base, '--', $dir)
    $lines += @(Invoke-GitText 'ls-files', '--others', '--exclude-standard', '--', $dir)
    $prefix = "$dir/"
    @($lines |
            ForEach-Object { ($_ -replace '\\', '/').Trim() } |
            Where-Object { $_.StartsWith($prefix) -and $_.EndsWith('.go') -and -not $_.EndsWith('_test.go') } |
            ForEach-Object { $_.Substring($prefix.Length) } |
            Sort-Object -Unique)
}

# A regular expression that matches every non-test .go file under -PackageDir (a directory on disk)
# except those in -Changed, or $null when every file is changed. Passed to gremlins as -E, it
# leaves exactly the changed files to mutate.
function Get-MutationExcludePattern {
    param(
        [Parameter(Mandatory)] [string] $PackageDir,
        [string[]] $Changed = @()
    )
    $root = (Resolve-Path -LiteralPath $PackageDir).Path
    $all = Get-ChildItem -LiteralPath $root -Recurse -File -Filter '*.go' |
        ForEach-Object { [IO.Path]::GetRelativePath($root, $_.FullName) -replace '\\', '/' } |
        Where-Object { -not $_.EndsWith('_test.go') }
    $unchanged = @($all | Where-Object { $Changed -notcontains $_ } | Sort-Object)
    if (-not $unchanged) { return $null }
    # Not [regex]::Escape: it also escapes spaces, and the pattern travels as one unquoted argument.
    foreach ($f in $unchanged) { if ($f -match '\s') { throw "cannot exclude '$f': a Go file name with whitespace" } }
    '^(?:' + (($unchanged | ForEach-Object { [regex]::Escape($_) }) -join '|') + ')$'
}
