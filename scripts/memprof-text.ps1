#requires -Version 7
param([ValidateRange(1,100)][int]$Repeat=3, [int]$TimeoutSec=60)
. "$PSScriptRoot/memprof-probe.ps1"
. "$PSScriptRoot/memprof-hotspots.ps1"
$suite = New-ProbeSuite text
$lengths = 0,1KB,4KB,16KB,64KB,128KB,200KB,256KB
$rows = foreach ($i in 1..$Repeat) {
    foreach ($n in $lengths) {
        foreach ($kind in 'plain','reply') {
            $run = Invoke-MemoryProbe $suite $kind $i $n $TimeoutSec
            $profile = Get-LayoutProfile $run.Run
            foreach ($p in $profile.PSObject.Properties) { $run | Add-Member -NotePropertyName $p.Name -NotePropertyValue $p.Value }
            $run
        }
    }
}
$rows | Export-Csv "$suite/runs.csv"
if (@($rows | Group-Object Width,Height,DPI,FontSize).Count -ne 1) { throw 'Layout conditions differ' }
if (@($rows | Group-Object Bytes,SHA256).Count -ne $lengths.Count) { throw 'Input mismatch' }
$summary = foreach ($kind in 'plain','reply') {
    foreach ($n in $lengths) {
        $group = @($rows | Where-Object { $_.Kind -eq $kind -and $_.Bytes -eq $n })
        $result = [ordered]@{Kind=$kind; Bytes=$n}
        foreach ($key in 'Live','ParagraphFlat','ParagraphCum','Glyph') {
            $values = @($group.$key | Where-Object { $null -ne $_ })
            $result[$key] = Get-ProbeMedian $values
            $result["${key}Samples"] = $values.Count
        }
        if (!$n) { $baseline = $result.Live }
        $result.LiveDelta = $result.Live - $baseline
        $result.LiveDeltaPerByte = if ($n) { $result.LiveDelta / $n }
        [pscustomobject]$result
    }
}
$summary | Export-Csv "$suite/summary.csv"
$summary | Format-Table Kind,Bytes,Live,ParagraphFlat,ParagraphCum,Glyph,LiveDeltaPerByte
