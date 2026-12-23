param([string]$Suite,[int]$Repeat)
$ErrorActionPreference='Stop'
Set-StrictMode -Version Latest
$rows = foreach ($kind in 'mygo-window','aibo-empty') {
    $dir = Join-Path $Suite "$kind-0-1"
    $samples = Import-Csv "$dir/samples.csv"
    $meta = Get-Content "$dir/meta.json" -Raw | ConvertFrom-Json
    if ($meta.status -ne 'complete') { throw "Incomplete probe $kind" }
    $steps = Get-Content "$dir/resize.json" -Raw | ConvertFrom-Json
    if ($steps.Count -ne 7*$Repeat) { throw "Incomplete steps $kind" }
    $base = @{}
    foreach ($step in $steps) {
        $row = [ordered]@{ Kind=$kind; Round=$step.Round; Step=$step.Step; State=$step.State; Width=$step.Width; Height=$step.Height; DPI=$step.DPI; Limited=$step.Limited }
        if ($step.State -eq 'minimized') {
            $row.Width = $null
            $row.Height = $null
        }
        $row.Pixels = if ($step.State -ne 'minimized') { $step.Width*$step.Height }
        foreach ($phase in 'before','after') {
            $key = "r$($step.Round)-$($step.Step)-$phase"
            $r = Get-Content "$dir/regions-$key.json" -Raw | ConvertFrom-Json
            $s = $samples[$r.SampleSeq]
            if ($r.Error -or $r.Phase -ne $key -or $r.PID -ne $s.proc_pid -or !$s.proc_private_bytes -or $s.seq -ne "$($r.SampleSeq)") { throw "Invalid step $key" }
            $row["${phase}_private"] = [long]$s.proc_private_bytes
            $row["${phase}_heap"] = [long]$s.go_heap_alloc_bytes
            $row["${phase}_regions"] = $r.Bytes.Private
            if (!$base.ContainsKey($phase)) {
                $first = Get-Content "$dir/regions-$phase.json" -Raw | ConvertFrom-Json
                $base[$phase] = [long]$samples[$first.SampleSeq].proc_private_bytes
            }
            $row["${phase}_delta"] = [long]$s.proc_private_bytes - $base[$phase]
        }
        [pscustomobject]$row
    }
}
$rows | Export-Csv "$Suite/resize.csv"
$rows | Format-Table Kind,Round,Step,Width,Height,Limited,before_private,before_delta,after_heap
