#requires -Version 7
param([string]$ReportDir)
. "$PSScriptRoot/memprof-probe.ps1"

$modes = 'default','free','gc','96MiB','64MiB'
$suite = if ($ReportDir) { (Resolve-Path $ReportDir).Path } else { New-ProbeSuite release }
$expected = @('start')
foreach ($round in 1..3) {
    $expected += @(1..10 | ForEach-Object { "r$round-open$_" })
}
$expected += 'idle0','idle30','after','idle60','idle120','resume'
$conditions = $null
$rows = foreach ($mode in $modes) {
    $dir = if ($ReportDir) { Join-Path $suite "release-$mode" } else {
        Invoke-MemoryProbe $suite retention 3 -TimeoutSec 200 -Sessions 10 -Release $mode
    }
    $info = Get-Content "$dir/probe.json" -Raw | ConvertFrom-Json
    $meta = Get-Content "$dir/meta.json" -Raw | ConvertFrom-Json
    $marks = @(Import-Csv "$dir/phases.csv" | Where-Object kind -eq mark)
    $samples = Import-Csv "$dir/samples.csv"
    if ($info.Kind -ne 'retention' -or $info.Bytes -ne 2048000 -or $info.RunID -ne "release-$mode" -or
        $meta.status -ne 'complete' -or $meta.pid -ne $info.PID -or $meta.run_id -ne $info.RunID -or
        ($marks.name -join ',') -ne ($expected -join ',')) { throw "Invalid experiment $dir" }
    $key = $info.Width,$info.Height,$info.DPI,$info.SHA256 -join ','
    if ($conditions -and $conditions -ne $key) { throw "Different session text or geometry in $dir" }
    $conditions = $key
    $idleStart = [long]($marks | Where-Object name -eq idle0).elapsed_ms
    foreach ($mark in $marks) {
        if ($mark.name -match '^idle(\d+)$' -and ([long]$mark.elapsed_ms - $idleStart) -lt (1000*[int]$Matches[1] - 10)) {
            throw "Early idle sample in $dir"
        }
        $s = $samples[[int]$mark.sample_seq]
        if ($s.seq -ne $mark.sample_seq -or $s.run_id -ne $info.RunID -or $s.proc_pid -ne $info.PID -or
            !$s.proc_private_bytes -or !$s.proc_working_set_bytes -or [long]$s.dropped) { throw "Invalid sample $mode $($mark.name)" }
        if ($mark.name -like 'idle*' -and ([int]$s.wb_sessions_loaded -ne 11 -or [int]$s.wb_messages -ne 10 -or
            [long]$s.wb_content_bytes -ne $info.Bytes)) { throw "Missing session data in $dir" }
        [pscustomobject]@{
            Mode=$mode; Step=$mark.name; ElapsedMS=[long]$mark.elapsed_ms; DurationMS=[long]$mark.detail/1000
            Private=[long]$s.proc_private_bytes; WorkingSet=[long]$s.proc_working_set_bytes
            HeapAlloc=[long]$s.go_heap_alloc_bytes
            IdleUnreleased=[long]$s.go_heap_idle_bytes - [long]$s.go_heap_released_bytes
            GoMemory=[long]$s.go_sys_bytes - [long]$s.go_heap_released_bytes
            NumGC=[long]$s.go_num_gc
        }
    }
}
$rows | Export-Csv "$suite/runs.csv"
$summary = foreach ($g in $rows | Group-Object Mode) {
    $byName = @{}
    foreach ($row in $g.Group) { $byName[$row.Step] = $row }
    $times = @($g.Group | Where-Object Step -like 'r*-open*' | ForEach-Object DurationMS | Sort-Object)
    $result = [ordered]@{
        Mode=$g.Name; ActiveGC=$byName.idle0.NumGC - $byName.start.NumGC
        IdleGC=$byName.idle120.NumGC - $byName.idle0.NumGC
        SwitchMedianMS=Get-ProbeMedian $times
        SwitchP95MS=$times[[math]::Ceiling(0.95*$times.Count)-1]
        ActionMS=$byName.after.DurationMS; ResumeMS=$byName.resume.DurationMS
    }
    foreach ($step in 'idle0','idle30','after','idle60','idle120','resume') {
        foreach ($metric in 'Private','WorkingSet','HeapAlloc','IdleUnreleased','GoMemory') {
            $result["${step}_${metric}_MiB"] = [math]::Round($byName[$step].$metric / 1MB,2)
        }
    }
    [pscustomobject]$result
}
$summary | Export-Csv "$suite/summary.csv"
$summary | Format-Table Mode,ActiveGC,IdleGC,SwitchMedianMS,ActionMS,ResumeMS,idle30_Private_MiB,after_Private_MiB,idle120_Private_MiB
Write-Host $suite
