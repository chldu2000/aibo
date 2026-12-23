#requires -Version 7
param(
    [ValidateNotNullOrEmpty()][string[]]$Scenario = @('window','resize','text','stream','retention'),
    [ValidateRange(1,100)][int]$Repeat = 3,
    [string]$OutDir = "$PSScriptRoot/../build/memprof-investigation",
    [string]$Baseline,
    [string]$ReportDir
)
$ErrorActionPreference='Stop'
Set-StrictMode -Version Latest
if ($ReportDir) {
    foreach ($key in 'Scenario','Repeat','OutDir') {
        if ($PSBoundParameters.ContainsKey($key)) { throw "ReportDir uses the recorded plan. Remove -$key." }
    }
    $root = (Resolve-Path -LiteralPath $ReportDir).Path
} else {
    $names = @($Scenario -split ',' | ForEach-Object { $_.Trim().ToLowerInvariant() } | Select-Object -Unique)
    if ($Baseline -and !(Test-Path -LiteralPath (Join-Path $Baseline 'summary.json') -PathType Leaf)) {
        throw 'Baseline must point to a previous investigation with summary.json'
    }
    foreach ($name in $names) {
        if ($name -notin 'window','resize','text','stream','retention') { throw "Unknown experiment $name" }
    }
    $root = (New-Item -ItemType Directory -Path (Join-Path $OutDir "investigation-$([guid]::NewGuid().ToString('N'))")).FullName
    Write-Host "Investigation $root"
    $plan = [ordered]@{Version=1; Repeat=$Repeat; Scenarios=$names; Errors=@{}; Finished=@()}
    $plan | ConvertTo-Json | Set-Content "$root/plan.json"
    $old = $env:AIBO_INVESTIGATION_SUITE
    try {
        foreach ($name in $names) {
            $env:AIBO_INVESTIGATION_SUITE = Join-Path $root $name
            try {
                if ($name -eq 'resize') {
                    & "$PSScriptRoot/memprof-window.ps1" -Scenario resize -Repeat $Repeat | Out-Host
                } else {
                    & "$PSScriptRoot/memprof-$name.ps1" -Repeat $Repeat | Out-Host
                }
                $plan.Finished += $name
            } catch {
                $plan.Errors[$name] = $_.Exception.Message
                Write-Warning "$name failed: $_"
            }
            $plan | ConvertTo-Json | Set-Content "$root/plan.json"
        }
    } finally { $env:AIBO_INVESTIGATION_SUITE = $old }
}
& "$PSScriptRoot/memprof-investigation-report.ps1" -Root $root -Baseline $Baseline
