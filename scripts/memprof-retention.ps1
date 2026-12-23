#requires -Version 7
param([ValidateRange(1,100)][int]$Repeat=3,[int]$TimeoutSec=0,[string]$ReportDir,[switch]$SkipLargeLayouts,[switch]$SkipHeldText,
    [ValidateRange(1,100)][int]$Sessions=1,[switch]$AgeHistory)
. "$PSScriptRoot/memprof-probe.ps1"
. "$PSScriptRoot/memprof-hotspots.ps1"
if ($ReportDir) {
    $suite = $ReportDir
    $dir = Join-Path $suite "retention-0-$Repeat"
} else {
    $suite = New-ProbeSuite retention -SkipLargeLayouts:$SkipLargeLayouts -SkipHeldText:$SkipHeldText
    if (!$TimeoutSec) { $TimeoutSec = 60 + 60*$Repeat }
    $dir = Invoke-MemoryProbe $suite retention $Repeat -TimeoutSec $TimeoutSec -Sessions $Sessions -AgeHistory:$AgeHistory
    if ($AgeHistory) { '61 seconds per switch' | Set-Content "$dir/age-history.txt" }
}
$meta = Get-Content "$dir/meta.json" -Raw | ConvertFrom-Json
$info = Get-Content "$dir/probe.json" -Raw | ConvertFrom-Json
$marks = @(Import-Csv "$dir/phases.csv" | Where-Object kind -eq snapshot)
$samples = Import-Csv "$dir/samples.csv"
$aged = Test-Path "$dir/age-history.txt"
if ($AgeHistory -and !$aged) { throw 'Expected an aged history run' }
$steps = 'open','switch','detached','closed','idle','reopen'
if ($Sessions -gt 1) {
    $steps = @(1..$Sessions | ForEach-Object { "open$_" }) + @('switch','idle')
}
if ($info.Bytes -ne 204800*$Sessions) { throw 'Session count mismatch' }
if ($meta.status -ne 'complete' -or $meta.pid -ne $info.PID -or $meta.run_id -ne $info.RunID -or
    $marks.Count -ne $Repeat*$steps.Count) { throw 'Incomplete retention experiment' }
$prev = $null
$last = @{}
$i = 0
$rows = foreach ($round in 1..$Repeat) {
    foreach ($step in $steps) {
        $mark = $marks[$i++]
        $sample = $samples[[int]$mark.sample_seq]
        $name = '{0:D3}-{1}' -f $i,$mark.name
        if ($mark.name -ne "r$round-$step" -or $mark.detail -ne "$name.pb.gz (gc)" -or
            $sample.seq -ne $mark.sample_seq -or !$sample.wb_sessions_loaded -or !$sample.wb_content_bytes) { throw "Missing sample $name" }
        if ($aged -and $Sessions -gt 1) {
            $opened = if ($step -match '^open(\d+)$') { [int]$Matches[1] } else { 0 }
            $loaded = if ($round -eq 1 -and $opened) { [Math]::Min(6, $opened+1) } else { [Math]::Min(6, $Sessions+1) }
            $messages = if ($opened -gt 5) { 6 } else { $loaded-1 }
            if ([int]$sample.wb_sessions_loaded -ne $loaded -or [int]$sample.wb_messages -ne $messages -or
                [long]$sample.wb_text_bytes -ne 204800*$messages -or $sample.wb_text_bytes -ne $sample.wb_content_bytes) {
                throw "Unexpected history cache at $name"
            }
        }
        $p = Get-LayoutProfile $dir $name
        $row = [ordered]@{ Round=$round; Step=$step; Loaded=$sample.wb_sessions_loaded; Messages=$sample.wb_messages
            Content=$sample.wb_content_bytes; Private=$sample.proc_private_bytes; WorkingSet=$sample.proc_working_set_bytes; Live=$p.Live; Glyph=$p.Glyph
            IdleUnreleased=[long]$sample.go_heap_idle_bytes - [long]$sample.go_heap_released_bytes
            ParagraphFlat=$p.ParagraphFlat; ParagraphCum=$p.ParagraphCum; Status=$p.Status }
        foreach ($key in 'Live','Glyph','ParagraphFlat','ParagraphCum') {
            $row["${key}Delta"] = if ($prev -and $null -ne $prev.$key -and $null -ne $p.$key) { $p.$key - $prev.$key }
            $row["${key}RoundDelta"] = if ($last[$step] -and $null -ne $last[$step].$key -and $null -ne $p.$key) { $p.$key - $last[$step].$key }
        }
        $prev = $p
        $last[$step] = $p
        [pscustomobject]$row
    }
}
$rows | Export-Csv "$suite/runs.csv"
$rows | Format-Table Round,Step,Loaded,Content,Live,Glyph,LiveDelta,GlyphDelta
