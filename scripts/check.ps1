param(
    [string]$Project = 'pangolin-verify-dev',
    [switch]$Race
)
$ErrorActionPreference = 'Stop'
$repoRoot = Split-Path -Parent $PSScriptRoot
if ($Project -notmatch '^pangolin-(verify|ci|release|realtime|dev|m[67])-[a-z0-9-]+$') {
    throw "project must be a dedicated pangolin-verify-*, pangolin-ci-*, pangolin-release-*, or pangolin-dev-* project"
}
Push-Location -LiteralPath $repoRoot
try {
    $arguments = @('scripts/verify.py', 'verify', '--project', $Project)
    if ($Race) { $arguments += '--race' }
    & python @arguments
    if ($LASTEXITCODE -ne 0) { throw "unified verification gate failed; inspect artifacts report" }
} finally {
    Pop-Location
}
