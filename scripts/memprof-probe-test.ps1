#requires -Version 7
. "$PSScriptRoot/memprof-probe.ps1"
. "$PSScriptRoot/memprof-hotspots.ps1"

if ((Get-ProbeMedian @(7,2,1)) -ne 2 -or (Get-ProbeMedian @(4,2)) -ne 3) { throw 'Median mismatch' }
$fixture = @'
Total: 88624699B
 50721097B  61332191B (flat, cum) 69.20% of Total
 48793805B  48793805B   9999: room = make([]Glyph, n)
'@
$p = Read-LayoutListing $fixture
if ($p.Live -ne 88624699 -or $p.ParagraphFlat -ne 50721097 -or $p.ParagraphCum -ne 61332191 -or $p.Glyph -ne 48793805) { throw 'Hotspot mismatch' }
$p = Read-LayoutListing 'Showing nodes accounting for 4203553B, 100% of 4203553B total'
if ($null -ne $p.Glyph -or $null -ne $p.ParagraphFlat) { throw 'Missing measurement reported as zero' }

$suite = New-ProbeSuite test
$sentinel = Start-Process -FilePath pwsh -ArgumentList '-NoProfile','-Command','Start-Sleep 30' -WindowStyle Hidden -PassThru
try {
    foreach ($case in 'invalid','go-idle') {
        try {
            Invoke-MemoryProbe $suite $case 1 -TimeoutSec 1
            throw 'Unexpected success'
        } catch {
            $pattern = if ($case -eq 'invalid') { '^Exit ' } else { '^Timeout ' }
            if ($_.Exception.Message -notmatch $pattern) { throw }
        }
    }
    if ($sentinel.HasExited) { throw 'Unrelated process stopped' }
    $probe = Get-Content "$suite/go-idle-0-1/probe.json" -Raw | ConvertFrom-Json
    if (Get-Process -Id $probe.PID -ErrorAction SilentlyContinue) { throw 'Timed out probe still alive' }
} finally {
    if (!$sentinel.HasExited) { $sentinel.Kill() }
    $sentinel.Dispose()
}
Write-Host 'Probe tests passed'
