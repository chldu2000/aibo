package memprof

import (
	"archive/zip"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// WriteInvestigation aggregates saved experiments and optionally compares
// their medians with a prior summary. Exit codes follow the compare command.
func WriteInvestigation(root, baseline string) (int, error) {
	out, err := loadInvestigation(root)
	if err != nil {
		return 3, err
	}
	if baseline != "" {
		var base investigation
		if err := readInvestigationJSON(filepath.Join(baseline, "summary.json"), &base); err != nil {
			out.Status = "incomplete"
			out.Problems = append(out.Problems, "baseline: "+err.Error())
		} else {
			out.Baseline = filepath.Base(baseline)
			out.compare(&base)
		}
	}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return 3, err
	}
	if err = os.WriteFile(filepath.Join(root, "summary.json"), data, 0600); err != nil {
		return 3, err
	}
	for name, write := range map[string]func(io.Writer) error{
		"summary.csv": out.writeCSV,
		"report.html": func(w io.Writer) error { return investigationPage.Execute(w, out) },
	} {
		f, err := os.Create(filepath.Join(root, name))
		if err != nil {
			return 3, err
		}
		err = write(f)
		closeErr := f.Close()
		if err != nil {
			return 3, err
		}
		if closeErr != nil {
			return 3, closeErr
		}
	}
	if err := archiveInvestigation(root); err != nil {
		return 3, err
	}
	fmt.Println(out.Status, filepath.Join(root, "report.html"))
	switch out.Status {
	case "complete", "compared":
		return 0, nil
	case "warn":
		return 1, nil
	default:
		return 2, nil
	}
}

func numberField(n *float64) string {
	if n == nil {
		return ""
	}
	return strconv.FormatFloat(*n, 'f', -1, 64)
}
func (out *investigation) writeCSV(w io.Writer) error {
	c := csv.NewWriter(w)
	if err := c.Write([]string{"experiment", "case", "metric", "status", "values", "median", "min", "max", "adjacent", "baseline", "change"}); err != nil {
		return err
	}
	if out.Status == "incomplete" || out.Status == "incomparable" {
		if err := c.Write([]string{"all", "", "", out.Status, "", "", "", "", "", "", ""}); err != nil {
			return err
		}
	}
	for _, e := range out.Suites {
		if e.Status == "failed" || e.Status == "incomplete" || e.Status == "incomparable" {
			if err := c.Write([]string{e.Name, "", "", e.Status, "", "", "", "", "", "", ""}); err != nil {
				return err
			}
		}
		for _, m := range e.Rows {
			v, err := json.Marshal(m.Values)
			if err != nil {
				return err
			}
			if err := c.Write([]string{e.Name, m.Case, m.Metric, m.Status, string(v), numberField(m.Median), numberField(m.Min), numberField(m.Max), numberField(m.Adjacent), numberField(m.Base), numberField(m.Change)}); err != nil {
				return err
			}
		}
	}
	c.Flush()
	return c.Error()
}

// Only include known result files, never the data, logs, module copy or executable.
func archiveInvestigation(root string) error {
	file, err := os.Create(filepath.Join(root, "investigation.zip"))
	if err != nil {
		return err
	}
	defer file.Close()
	z := zip.NewWriter(file)
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		if d.IsDir() {
			switch strings.ToLower(d.Name()) {
			case "data", "logs", "bin", "mygo", ".git":
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		switch d.Name() {
		case "summary.json", "summary.csv", "report.html", "plan.json", "mygo.txt", "runs.csv", "resize.csv", "resize.json", "policy.json", "probe.json", "meta.json", "samples.csv", "phases.csv", "agents.csv":
		default:
			if filepath.Base(filepath.Dir(path)) != "snapshots" || !(strings.HasSuffix(path, ".pb.gz") || strings.HasSuffix(path, ".json")) {
				if !strings.HasPrefix(d.Name(), "regions-") || !strings.HasSuffix(path, ".json") {
					return nil
				}
			}
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		dest, err := z.Create(filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		_, err = io.Copy(dest, in)
		return err
	})
	if err != nil {
		return err
	}
	return z.Close()
}

func formatMeasurement(key string, v *float64) string {
	if v == nil {
		return "—"
	}
	switch key {
	case "Loaded", "Messages", "Updates", "EmitMS", "LayoutMS":
		return numberField(v)
	}
	return fmt.Sprintf("%.2f", *v/(1<<20))
}
func trialValues(m measurement) string {
	parts := []string{}
	for _, v := range m.Values {
		if v == nil {
			parts = append(parts, "—")
			continue
		}
		parts = append(parts, formatMeasurement(m.Metric, f64(float64(*v))))
	}
	return strings.Join(parts, " / ")
}

// Overview bars share one scale within each experiment, independent of the
// order of the detailed metrics below them.
type overviewBar struct {
	Label, Value string
	Percent      float64
}

func (e experiment) Overview() []overviewBar {
	key := map[string]string{"window": "before_proc_private_bytes", "resize": "before_private", "text": "Live", "stream": "final_peak_private", "retention": "Glyph"}[e.Name]
	var bars []overviewBar
	var peak float64
	for _, m := range e.Rows {
		if m.Metric != key || m.Median == nil {
			continue
		}
		peak = max(peak, *m.Median)
		bars = append(bars, overviewBar{m.Case, formatMeasurement(key, m.Median), *m.Median})
	}
	if peak > 0 {
		for i := range bars {
			bars[i].Percent = bars[i].Percent * 100 / peak
		}
	}
	return bars
}

func (e experiment) Title() string {
	return map[string]string{
		"window":    "启动阶段 · GC 前私有提交",
		"resize":    "窗口尺寸 · GC 前私有提交",
		"text":      "文本长度 · 存活堆",
		"stream":    "回复分块 · 布局完成前私有提交峰值",
		"retention": "会话视图 · 存活字形数组",
	}[e.Name]
}

var investigationPage = template.Must(template.New("investigation").Funcs(template.FuncMap{"value": formatMeasurement, "trials": trialValues, "run": func(s string) bool { return !strings.Contains(s, " ") }}).Parse(`<!doctype html>
<html lang="zh"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>aibo 内存调查</title>
<style>
body{margin:3vw auto;padding:0 2vw;max-width:1460px;background:#f5f7fa;color:#192f46;font:15px/1.55 system-ui}a{color:#00665c}nav a,details a{display:inline-block;margin-right:18px}
section{margin-top:28px;background:white;border:1px solid #dbe4eb;padding:18px;border-radius:12px}
h1,h2{margin:0 0 10px}small,summary{color:#47627a}summary{cursor:pointer}div{overflow:auto;max-height:72vh;margin-top:14px}table{width:100%;border-collapse:collapse;white-space:nowrap;font-size:14px;font-variant-numeric:tabular-nums}
th,td{text-align:right;padding:7px 10px;border-bottom:1px solid #e4ebf0}td:first-child,td:nth-child(2){text-align:left}th{position:sticky;top:0;color:white;background:#1c405d}tr:hover{background:#e4f4f2}b{color:#00665c}.warn,.incomplete,.failed,.incomparable{color:#a13d0c;background:#fff1dd}.unsampled{color:#65717c}
figure{margin:18px 0;padding:14px;background:#f3f8fa;border-radius:8px}figcaption{font-weight:600;margin:0 0 12px}figure label{display:grid;grid-template-columns:minmax(110px,185px) minmax(70px,1fr) 76px;align-items:center;gap:10px;font-variant-numeric:tabular-nums;font-size:13px}figure span{text-align:right}progress{width:100%;height:12px;accent-color:#00796d}nav{display:flex;gap:10px;flex-wrap:wrap}nav a{padding:6px 12px;background:white;border:1px solid #dbe4eb;border-radius:6px;text-decoration:none}summary{padding:6px 0}
</style>
<h1>aibo 内存调查</h1>
<p><b class="{{.Status}}">{{.Status}}</b> · 实验版本 {{.Version}} · {{.Repeat}} 轮 {{if .Baseline}} · 基线 {{.Baseline}}{{end}}</p>
<nav>{{range .Suites}}<a href="#{{.Name}}">{{.Name}} · {{.Status}}</a>{{end}}</nav>
{{range .Problems}}<p class="failed">{{.}}</p>{{end}}
<p>内存以 MiB 计，EmitMS 和 LayoutMS 以毫秒计，消息、会话和更新为次数。相邻差是同组相邻条件的中位数之差。基线差是本次减基线。— 表示无数据或不适用。</p>
<p>Glyph 为字形数组估计，包含在 ParagraphFlat 中。ParagraphCum 还含下游分配。unsampled 表示至少一次缺少热点样本，不作回归判断。累计分配包括已回收内存。</p>
{{range .Suites}}{{$e:=.}}
<section id="{{.Name}}"><h2>{{.Name}} · <b class="{{.Status}}">{{.Status}}</b></h2>
<small>{{.Build.Label}} · {{.Build.Go}} · {{.MyGO}}</small>
{{if .BaselineBuild}}<br><small>基线 {{.BaselineBuild}} · {{.BaselineMyGO}}</small>{{end}}
{{if .Problem}}<p class="failed">{{.Problem}}</p>{{end}}
{{with .Overview}}<figure><figcaption>{{$e.Title}}（MiB）</figcaption>{{range .}}<label>{{.Label}}<progress max="100" value="{{.Percent}}"></progress><span>{{.Value}}</span></label>{{end}}</figure>{{end}}
{{range .Rows}}{{if eq .Status "warn"}}<p class="warn">{{.Case}} · {{.Metric}} 增加 {{value .Metric .Change}} MiB，超过回归阈值。</p>{{end}}{{end}}
<details><summary>查看每个进程的采样条件与时间曲线</summary>
{{range $id,$c:=.Conditions}}{{if run $id}}<a href="{{$e.Name}}/{{$id}}/report.html">{{$id}} · {{$c.Platform.OS}}/{{$c.Platform.Arch}} · {{$c.Width}}×{{$c.Height}} · {{$c.DPI}} DPI · {{$c.Sampling.IntervalMS}} ms</a>{{end}}{{end}}</details>
<div><table><thead><tr><th>条件<th>指标<th>各轮<th>中位数<th>最小<th>最大<th>相邻差<th>基线<th>基线差<th>状态</tr></thead><tbody>
{{range .Rows}}<tr class="{{.Status}}"><td>{{.Case}}<td>{{.Metric}}<td>{{trials .}}<td><strong>{{value .Metric .Median}}</strong><td>{{value .Metric .Min}}<td>{{value .Metric .Max}}<td>{{value .Metric .Adjacent}}<td>{{value .Metric .Base}}<td>{{value .Metric .Change}}<td>{{.Status}}</tr>{{end}}
</tbody></table></div></section>{{end}}</html>`))
