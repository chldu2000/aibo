package memprof

import (
	"fmt"
	"html/template"
	"io"
	"strings"
	"time"
)

// DefaultMaxPoints is how many points a chart draws at most.
const DefaultMaxPoints = 600

// Chart geometry, in SVG units.
const (
	chartW, chartH = 900, 150
	padL, padR     = 80, 10
	padT, padB     = 10, 20
)

type phaseMark struct {
	X     float64
	Label string
	Kind  string
}

type rect struct{ X, W float64 }

type chartView struct {
	S          *Series
	Lines      []string
	Dots       [][2]float64
	YTop, YBot string
	Drawn      int
}

type reportView struct {
	A        *Analysis
	Title    string
	Made     string
	Groups   []groupView
	Phases   []phaseMark
	GapRects []rect
	GCBars   []gcBar
	XEnd     string
	W, H     int
	PadL     int
	Bottom   int
}

type groupView struct {
	Name   string
	Charts []chartView
}

type gcBar struct {
	X, W, Y, H float64
	Title      string
}

// WriteReport writes the run's report as one HTML file that needs no
// network and no server: styles and charts (SVG) are inline, and every
// value from the run is escaped.
func WriteReport(w io.Writer, a *Analysis, maxPoints int) error {
	if maxPoints <= 0 {
		maxPoints = DefaultMaxPoints
	}
	v := reportView{A: a, Title: "aibo memory: " + a.Run.Meta.RunID, Made: time.Now().Format(time.RFC3339),
		W: chartW, H: chartH, PadL: padL, Bottom: chartH - padB, XEnd: formatMS(a.EndMS - a.StartMS)}
	span := float64(a.EndMS - a.StartMS)
	if span <= 0 {
		span = 1
	}
	x := func(ms int64) float64 { return padL + float64(ms-a.StartMS)/span*float64(chartW-padL-padR) }
	for _, p := range a.Run.Phases {
		v.Phases = append(v.Phases, phaseMark{X: x(p.ElapsedMS), Label: p.Kind + " " + p.Name, Kind: p.Kind})
	}
	for _, g := range a.Gaps {
		if strings.HasPrefix(g.Why, "no samples") {
			v.GapRects = append(v.GapRects, rect{X: x(g.FromMS), W: x(g.ToMS) - x(g.FromMS)})
		}
	}
	var maxGC int64
	for _, g := range a.GC {
		maxGC = max(maxGC, g.Count)
	}
	for _, g := range a.GC {
		h := float64(g.Count) / float64(maxGC) * 40
		v.GCBars = append(v.GCBars, gcBar{X: x(g.FromMS), W: max(1, x(g.ToMS)-x(g.FromMS)), Y: 45 - h, H: h,
			Title: fmt.Sprintf("%d GC between %s and %s", g.Count, formatMS(g.FromMS), formatMS(g.ToMS))})
	}
	groups := map[string]*groupView{}
	var order []string
	for _, s := range a.Series {
		g := groups[s.Group]
		if g == nil {
			g = &groupView{Name: s.Group}
			groups[s.Group] = g
			order = append(order, s.Group)
		}
		g.Charts = append(g.Charts, chart(s, a, maxPoints, x))
	}
	for _, n := range order {
		v.Groups = append(v.Groups, *groups[n])
	}
	return reportTemplate.Execute(w, v)
}

func chart(s *Series, a *Analysis, maxPoints int, x func(int64) float64) chartView {
	lo, hi := int64(0), s.Summary.Peak.Value
	for _, seg := range s.Segments {
		for _, p := range seg {
			lo = min(lo, p.Value)
		}
	}
	if hi <= lo {
		hi = lo + 1
	}
	y := func(v int64) float64 {
		return chartH - padB - float64(v-lo)/float64(hi-lo)*float64(chartH-padB-padT)
	}
	c := chartView{S: s, YTop: FormatValue(hi, s.Unit), YBot: FormatValue(lo, s.Unit)}
	for _, seg := range Downsample(s.Segments, a.StartMS, a.EndMS, maxPoints) {
		c.Drawn += len(seg)
		if len(seg) == 1 {
			c.Dots = append(c.Dots, [2]float64{x(seg[0].MS), y(seg[0].Value)})
			continue
		}
		var b strings.Builder
		for i, p := range seg {
			if i > 0 {
				b.WriteByte(' ')
			}
			fmt.Fprintf(&b, "%.1f,%.1f", x(p.MS), y(p.Value))
		}
		c.Lines = append(c.Lines, b.String())
	}
	return c
}

var reportTemplate = template.Must(template.New("report").Funcs(template.FuncMap{
	"value":  FormatValue,
	"change": FormatChange,
	"ms":     formatMS,
	"bytes":  FormatBytes,
	"signed": FormatSigned,
	"when":   func(t time.Time) string { return t.Format("2006-01-02 15:04:05") },
	"ended": func(t *time.Time) string {
		if t == nil {
			return "not recorded: the process did not stop normally"
		}
		return t.Format("2006-01-02 15:04:05")
	},
}).Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'">
<title>{{.Title}}</title>
<style>
body{font:14px system-ui,sans-serif;margin:24px;color:#222;max-width:1000px}
h1{font-size:20px}h2{font-size:17px;margin-top:28px;border-bottom:1px solid #ddd}h3{font-size:14px;margin:16px 0 4px}
table{border-collapse:collapse;margin:6px 0}td,th{padding:3px 8px;border-bottom:1px solid #eee;text-align:left;vertical-align:top}
td.n{text-align:right;font-variant-numeric:tabular-nums;white-space:nowrap}
.muted{color:#777}.bad{color:#b00;font-weight:600}
svg{display:block;background:#fafafa;border:1px solid #eee}
.line{fill:none;stroke:#2a6fdb;stroke-width:1.4}.dot{fill:#2a6fdb}
.phase{stroke:#999;stroke-dasharray:3 3}.phase.fail{stroke:#c00}.phase.snapshot{stroke:#7a3}
.gap{fill:#f3d6d6}.gc{fill:#e39b3a}.axis{font-size:11px;fill:#666}
</style></head><body>
<h1>{{.Title}}</h1>
<p class="muted">Made {{.Made}} from {{.A.Run.Dir}}. Bytes are in binary units (KiB = 1024 B); counts are plain numbers. Summaries use every sample; charts draw at most a few hundred points each, keeping each stretch's lowest and highest.</p>
{{with .A.Run}}{{$m := .Meta}}
<h2>Run</h2>
<table>
<tr><th>Status</th><td>{{if eq .Status "complete"}}complete{{else}}<span class="bad">{{.Status}}</span>{{end}}</td></tr>
<tr><th>Build</th><td>{{$m.Build.Label}} <span class="muted">{{$m.Build.Module}} {{$m.Build.Go}}{{if $m.Build.Tags}}, tags {{$m.Build.Tags}}{{end}}</span></td></tr>
<tr><th>Platform</th><td>{{$m.Platform.OS}}/{{$m.Platform.Arch}}, {{$m.Platform.CPUs}} CPUs</td></tr>
<tr><th>Process</th><td>pid {{$m.PID}}, started {{when $m.ProcessStart}}</td></tr>
<tr><th>Sampling</th><td>from {{when $m.Started}} to {{ended $m.Ended}}; every {{ms $m.Sampling.IntervalMS}}, {{$m.Samples}} samples written, {{$m.Dropped}} dropped, {{$m.WriteFailures}} failed to write; no GC forced by sampling</td></tr>
{{if $m.FirstError}}<tr><th>First error</th><td class="bad">{{$m.FirstError}}</td></tr>{{end}}
{{range $k, $v := $m.Extra}}<tr><th>{{$k}}</th><td>{{$v}}</td></tr>{{end}}
</table>
{{range .Problems}}<p class="bad">Not read: {{.}}</p>{{end}}
{{end}}

<h2>Summary</h2>
<table>
<tr><th>Metric</th><th>Unit</th><th>First</th><th>Peak</th><th>at</th><th>Last</th><th>Net change</th><th>Missing</th></tr>
{{range .A.Series}}{{$u := .Unit}}<tr><td>{{.Name}}</td><td>{{$u}}</td>
<td class="n">{{value .Summary.First.Value $u}}</td><td class="n">{{value .Summary.Peak.Value $u}}</td><td class="n">{{ms .Summary.Peak.MS}}</td>
<td class="n">{{value .Summary.Last.Value $u}}</td><td class="n">{{change .Summary.Net $u}}</td><td class="n">{{.Summary.Missing}}</td></tr>
{{end}}</table>

<h2>Gaps</h2>
{{if .A.Gaps}}<table><tr><th>From</th><th>To</th><th>What</th></tr>
{{range .A.Gaps}}<tr><td class="n">{{ms .FromMS}}</td><td class="n">{{ms .ToMS}}</td><td>{{.Why}}</td></tr>{{end}}
</table>{{else}}<p>None: every sample came, with every value.</p>{{end}}

{{if .A.Run.Phases}}<h2>Phases</h2>
<table><tr><th>Time</th><th>Kind</th><th>Name</th><th>Detail</th></tr>
{{range .A.Run.Phases}}<tr><td class="n">{{ms .ElapsedMS}}</td><td>{{.Kind}}</td><td>{{.Name}}</td><td>{{.Detail}}</td></tr>{{end}}
</table>{{end}}

{{$v := .}}
{{range .Groups}}<h2>{{.Name}}</h2>
{{range .Charts}}<h3>{{.S.Name}} <span class="muted">({{.S.Unit}}; {{.Drawn}} of {{.S.Summary.Present}} points drawn)</span></h3>
<svg viewBox="0 0 {{$v.W}} {{$v.H}}" width="{{$v.W}}" height="{{$v.H}}" role="img" aria-label="{{.S.Name}}">
{{range $v.GapRects}}<rect class="gap" x="{{.X}}" y="0" width="{{.W}}" height="{{$v.Bottom}}"><title>no samples</title></rect>{{end}}
{{range $v.Phases}}<line class="phase {{.Kind}}" x1="{{.X}}" x2="{{.X}}" y1="0" y2="{{$v.Bottom}}"><title>{{.Label}}</title></line>{{end}}
{{range .Lines}}<polyline class="line" points="{{.}}"/>{{end}}
{{range .Dots}}<circle class="dot" cx="{{index . 0}}" cy="{{index . 1}}" r="2"/>{{end}}
<text class="axis" x="4" y="14">{{.YTop}}</text><text class="axis" x="4" y="{{$v.Bottom}}">{{.YBot}}</text>
<text class="axis" x="{{$v.PadL}}" y="{{$v.H}}" dy="-4">0s</text><text class="axis" x="{{$v.W}}" y="{{$v.H}}" dx="-40" dy="-4">{{$v.XEnd}}</text>
</svg>
{{end}}{{end}}

{{if .A.GC}}<h2>Garbage collections per interval</h2>
<p>{{.A.GCTotal}} collections in {{len .A.GC}} of the intervals between samples.</p>
<svg viewBox="0 0 {{.W}} 50" width="{{.W}}" height="50">
{{range .GCBars}}<rect class="gc" x="{{.X}}" y="{{.Y}}" width="{{.W}}" height="{{.H}}"><title>{{.Title}}</title></rect>{{end}}
</svg>
<table><tr><th>From</th><th>To</th><th>GCs</th></tr>
{{range .A.GC}}<tr><td class="n">{{ms .FromMS}}</td><td class="n">{{ms .ToMS}}</td><td class="n">{{.Count}}</td></tr>{{end}}
</table>{{end}}

{{if .A.Agents}}<h2>Agent processes</h2>
<p class="muted">Each process an Agent adapter started, and theirs; nothing else the app starts. Private bytes are each process's own; working sets share pages, so their sum overstates.</p>
<table><tr><th>PID</th><th>Image</th><th>Agent</th><th>Root PID</th><th>Depth</th><th>Created</th><th>Exited</th><th>Code</th><th>Peak private</th><th>Peak working set</th><th>Last private</th><th>Samples</th><th>State</th></tr>
{{range .A.Agents}}<tr><td>{{.PID}}</td><td>{{.Image}}</td><td>{{.Agent}}</td><td>{{.Root}}</td><td>{{.Depth}}</td><td>{{.Created}}</td><td>{{.Exited}}</td><td>{{.ExitCode}}</td>
<td class="n">{{bytes .PeakPrivate}}</td><td class="n">{{bytes .PeakWorkingSet}}</td><td class="n">{{bytes .LastPrivate}}</td><td class="n">{{.Samples}}</td><td>{{.State}}{{if .Error}} <span class="bad">{{.Error}}</span>{{end}}</td></tr>{{end}}
</table>{{end}}

{{with .A.Run.Scenarios}}<h2>Scenarios</h2>
<p>Set version {{.Version}}, GC policy {{.GCPolicy}}{{if not .Complete}}, <span class="bad">not complete</span>{{end}}.</p>
<table><tr><th>Scenario</th><th>Status</th><th>From</th><th>To</th><th>Steps</th><th>Snapshot</th><th>Error</th></tr>
{{range .Results}}<tr><td>{{.Name}}</td><td>{{if eq .Status "passed"}}passed{{else}}<span class="bad">{{.Status}}</span>{{end}}</td><td class="n">{{ms .StartMS}}</td><td class="n">{{ms .EndMS}}</td><td class="n">{{.Steps}}</td><td>{{.Snapshot}}</td><td>{{.Error}}</td></tr>{{end}}
</table>{{end}}

{{if .A.Run.Snapshots}}<h2>Heap snapshots</h2>
<table><tr><th>#</th><th>Name</th><th>File</th><th>Taken</th><th>GC first</th></tr>
{{range .A.Run.Snapshots}}<tr><td>{{.Number}}</td><td>{{.Name}}</td><td>{{.File}}</td><td>{{when .Time}}</td><td>{{.GC}}</td></tr>{{end}}
</table>
{{if .A.DiffError}}<p class="bad">The first and last snapshots could not be compared: {{.A.DiffError}}</p>{{end}}
{{with .A.HeapDiff}}<h3>Last minus first</h3>
{{range .Metrics}}<p><b>{{.Metric}}</b>: {{bytes .BaseTotal}} → {{bytes .NewTotal}} ({{signed .Delta}})</p>
<table><tr><th>Delta</th><th>First</th><th>Last</th><th>Function</th></tr>
{{range .Top}}<tr><td class="n">{{signed .Delta}}</td><td class="n">{{bytes .Base}}</td><td class="n">{{bytes .New}}</td><td>{{.Func}}</td></tr>{{end}}
</table>{{end}}
<ul>{{range .Warnings}}<li class="muted">{{.}}</li>{{end}}</ul>
{{end}}{{end}}
</body></html>`))
