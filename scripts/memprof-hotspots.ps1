# pprof -list uses the source corresponding to the build. Keep the listing
# with the profile so the allocation site can be checked after an upgrade.
function Read-LayoutListing([string]$Listing) {
    $result = [ordered]@{Live=$null; ParagraphFlat=$null; ParagraphCum=$null; Glyph=$null; Status='no paragraph sample'}
    if ($Listing -notmatch '(?m)(?:^Total: |of )(\d+)B(?: total)?\s*$') { throw 'Missing pprof total' }
    $result.Live = [long]$Matches[1]
    if ($Listing -match '(?m)^\s*(\d+B|\.)\s+(\d+)B \(flat, cum\)') {
        $result.ParagraphCum = [long]$Matches[2]
        if ($Matches[1] -ne '.') { $result.ParagraphFlat = [long]$Matches[1].TrimEnd('B') }
        $result.Status = 'glyph site unavailable or unsampled'
        $sites = [regex]::Matches($Listing,'(?m)^\s*(\d+)B\s+\d+B\s+\d+:\s+.*make\(\[\]Glyph,')
        if ($sites.Count -eq 1) {
            $result.Glyph = [long]$sites[0].Groups[1].Value
            $result.Status = 'sampled'
        }
    }
    [pscustomobject]$result
}

function Get-LayoutProfile($Run,$Name='001-steady') {
    $file = (Get-Item "$Run/snapshots/$Name.pb.gz").FullName
    $symbol = 'github\.com/egoist/mygo/internal/text\.\(\*System\)\.paragraph$'
    $listing = go tool pprof -inuse_space -unit=bytes -list $symbol $file 2>&1 | Out-String
    if ($listing -match 'no matches found') {
        $listing = go tool pprof -inuse_space -unit=bytes -top -nodecount=5 $file | Out-String
    }
    if ($LASTEXITCODE) { throw "pprof failed for $file $listing" }
    $output = if ($Name -eq '001-steady') { 'layout' } else { $Name }
    $listing | Set-Content "$Run/$output.txt"
    Read-LayoutListing $listing
}
