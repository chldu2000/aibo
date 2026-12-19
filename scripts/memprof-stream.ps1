#requires -Version 7
param([ValidateRange(1,100)][int]$Repeat=3, [int]$TimeoutSec=75, [string]$ReportDir)
. "$PSScriptRoot/memprof-probe.ps1"
. "$PSScriptRoot/memprof-hotspots.ps1"
$suite = if ($ReportDir) { $ReportDir } else { New-ProbeSuite stream }
$rows = foreach ($i in 1..$Repeat) {
    foreach ($count in 1,20,100,400,1600) {
        $dir = if ($ReportDir) { Join-Path $suite "stream-$count-$i" } else {
            Invoke-MemoryProbe $suite stream $i $count $TimeoutSec
        }
        $info = Get-Content "$dir/probe.json" -Raw | ConvertFrom-Json
        $meta = Get-Content "$dir/meta.json" -Raw | ConvertFrom-Json
        if ($meta.status -ne 'complete' -or $info.PID -ne $meta.pid -or $info.RunID -ne $meta.run_id) { throw "Invalid run $dir" }
        $samples = Import-Csv "$dir/samples.csv"
        $marks = @(Import-Csv "$dir/phases.csv" | Where-Object kind -eq snapshot)
        if (($marks.name -join ',') -ne 'start,final,idle' -or $info.Chunks -ne $count -or $info.Bytes -ne 204800) { throw "Incomplete $dir" }
        $row = [ordered]@{Iteration=$i; Chunks=$count; Updates=$info.Updates; EmitMS=$info.EmitMS; LayoutMS=$info.LayoutMS; Width=$info.Width; Height=$info.Height; DPI=$info.DPI; Font=$info.FontSize; SHA256=$info.SHA256}
        $first = [int]$marks[0].sample_seq
        foreach ($name in '001-start','002-final','003-idle') {
            $profile = Get-LayoutProfile $dir $name
            $alloc = go tool pprof -alloc_space -unit=bytes -top -nodecount=1 "$dir/snapshots/$name.pb.gz" | Out-String
            if ($LASTEXITCODE -or $alloc -notmatch 'of (\d+)B total') { throw "Missing allocation total $dir" }
            $total = [long]$Matches[1]
            if ($name -eq '001-start') { $base = $total }
            $stage = $name.Substring(4)
            $row["${stage}_live"] = $profile.Live
            $row["${stage}_glyph"] = $profile.Glyph
            $row["${stage}_allocated_since_start"] = $total - $base
            $last = [int]($marks | Where-Object name -eq $stage).sample_seq
            $interval = $samples[$first..$last]
            if ($interval | Where-Object { !$_.proc_private_bytes }) { throw "Missing process sample $dir" }
            $row["${stage}_peak_private"] = ($interval | ForEach-Object { [long]$_.proc_private_bytes } | Measure-Object -Maximum).Maximum
            $first = $last
        }
        [pscustomobject]$row
    }
}
$rows | Export-Csv "$suite/runs.csv"
if (@($rows | Group-Object Width,Height,DPI,Font,SHA256).Count -ne 1) { throw 'Different stream conditions' }
$summary = foreach ($g in $rows | Group-Object Chunks) {
    $r = [ordered]@{Chunks=$g.Name}
    foreach ($key in 'Updates','EmitMS','LayoutMS','final_peak_private','final_allocated_since_start','final_live','final_glyph','idle_live','idle_glyph') {
        $values = @($g.Group.$key | Where-Object { $null -ne $_ })
        $r[$key] = Get-ProbeMedian $values
        if ($key -like '*glyph') { $r["${key}_samples"] = $values.Count }
    }
    [pscustomobject]$r
}
$summary | Export-Csv "$suite/summary.csv"
$summary | Format-Table
