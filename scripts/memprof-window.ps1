#requires -Version 7
param([ValidateRange(1,100)][int]$Repeat=3, [int]$TimeoutSec=60, [ValidateSet('baseline','resize')]$Scenario='baseline')
. "$PSScriptRoot/memprof-probe.ps1"
$suite = New-ProbeSuite window
if ($Scenario -eq 'resize') {
    if (!$PSBoundParameters.ContainsKey('TimeoutSec')) { $TimeoutSec = 60 + 150*$Repeat }
    foreach ($kind in 'mygo-window','aibo-empty') {
        Invoke-MemoryProbe $suite $kind 1 -TimeoutSec $TimeoutSec -Resize $Repeat | Out-Null
    }
    & "$PSScriptRoot/memprof-resize-report.ps1" $suite $Repeat
    return
}
$kinds = 'go-only','go-idle','mygo-window','mygo-text','mygo-widgets','aibo-shell','aibo-empty'
$rows = foreach ($i in 1..$Repeat) {
    foreach ($kind in $kinds) {
        Invoke-MemoryProbe $suite $kind $i -TimeoutSec $TimeoutSec
    }
}
$rows | Export-Csv "$suite/runs.csv"
if (@($rows | Where-Object Width | Group-Object Width,Height,DPI).Count -ne 1) { throw 'Client geometry mismatch' }
$previous = @{}
$summary = foreach ($kind in $kinds) {
    $group = @($rows | Where-Object Kind -eq $kind)
    $result = [ordered]@{Kind=$kind}
    foreach ($key in $group[0].PSObject.Properties.Name -match '^(before|after)_') {
        $n = Get-ProbeMedian $group.$key
        $result[$key] = $n
        $result["delta_$key"] = if ($previous.ContainsKey($key)) { $n - $previous[$key] }
        $previous[$key] = $n
    }
    [pscustomobject]$result
}
$summary | Export-Csv "$suite/summary.csv"
$summary | Format-Table Kind,before_proc_private_bytes,delta_before_proc_private_bytes,after_go_heap_alloc_bytes
