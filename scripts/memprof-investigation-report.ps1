param([Parameter(Mandatory)][string]$Root,[string]$Baseline)
$ErrorActionPreference = 'Stop'
$Root = (Resolve-Path -LiteralPath $Root).Path
if ($Baseline) {
    $Baseline = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Baseline)
    if ($Baseline -eq $Root) { throw 'Use a separate investigation directory as the baseline.' }
}
Push-Location (Split-Path $PSScriptRoot)
try {
    go run ./cmd/aibo-memprof investigation "-baseline=$Baseline" $Root | Out-Host
    if ($LASTEXITCODE) {
        if (Test-Path -LiteralPath "$Root/summary.json") {
            $status = (Get-Content -LiteralPath "$Root/summary.json" -Raw | ConvertFrom-Json).Status
            throw "Investigation $status. See $Root/report.html"
        }
        throw "Could not generate the report for $Root"
    }
} finally { Pop-Location }
$Root
