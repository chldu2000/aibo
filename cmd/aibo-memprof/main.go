// Command aibo-memprof works with aibo's memory profiles: it writes the
// scenarios' fixed data, takes heap snapshots of a profiling instance,
// compares snapshots, draws a run's report, and compares a run with a
// baseline. See docs/memory-profiling.md.
//
//	go run ./cmd/aibo-memprof seed -dir <new data directory>
//	go run ./cmd/aibo-memprof snapshot -addr 127.0.0.1:<port> -out <dir> -name <name> [-gc]
//	go run ./cmd/aibo-memprof diff [-top 20] [-cum] [-json] <base.pb.gz> <new.pb.gz>
//	go run ./cmd/aibo-memprof report [-o report.html] [-max-points 600] <run directory>
//	go run ./cmd/aibo-memprof compare [-thresholds t.json] [-metrics a,b] [-json] <baseline run> <candidate run>
//
// compare exits 0 when the candidate passes, 1 when it warns, and 2 when
// the runs cannot be compared or a scenario failed; every command exits 3
// on an error of its own.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chldu2000/aibo/internal/memprof"
)

const usage = `usage: aibo-memprof <command> [flags] [args]

commands:
  investigation   summarize and compare Windows memory investigation suites
  seed      write the memory scenarios' fixed data to a new data directory
  snapshot  take a heap snapshot of a profiling instance of aibo
  diff      compare two heap snapshots (new - base)
  report    write a run's HTML report
  compare   compare a candidate run with a baseline run

Run aibo-memprof <command> -h for its flags.`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(3)
	}
	cmds := map[string]func([]string) (int, error){
		"seed": seedCmd, "snapshot": snapshotCmd, "diff": diffCmd,
		"report": reportCmd, "compare": compareCmd, "investigation": investigationCmd,
	}
	run, ok := cmds[os.Args[1]]
	if !ok {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(3)
	}
	code, err := run(os.Args[2:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "aibo-memprof "+os.Args[1]+": "+err.Error())
		if code == 0 {
			code = 3
		}
	}
	os.Exit(code)
}

func investigationCmd(args []string) (int, error) {
	fs := flag.NewFlagSet("investigation", flag.ContinueOnError)
	base := fs.String("baseline", "", "baseline investigation directory")
	dirs, err := parse(fs, args, 1, "<investigation directory>")
	if err != nil {
		return 3, err
	}
	return memprof.WriteInvestigation(dirs[0], *base)
}

// parse parses a command's flags, wanting n arguments (-1 for any).
func parse(fs *flag.FlagSet, args []string, n int, what string) ([]string, error) {
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "usage: aibo-memprof %s [flags] %s\n", fs.Name(), what)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if n >= 0 && fs.NArg() != n {
		fs.Usage()
		return nil, fmt.Errorf("wants %s", what)
	}
	return fs.Args(), nil
}

func seedCmd(args []string) (int, error) {
	fs := flag.NewFlagSet("seed", flag.ContinueOnError)
	dir := fs.String("dir", "", "the new data directory (must have no database yet)")
	if _, err := parse(fs, args, 0, ""); err != nil {
		return 3, err
	}
	if *dir == "" {
		return 3, errors.New("-dir is required")
	}
	p := memprof.DefaultScenarioParams
	start := time.Now()
	if err := seed(*dir, p); err != nil {
		return 3, err
	}
	n := 0
	for _, s := range memprof.SeedSessions(p) {
		n += s.Messages
	}
	fmt.Printf("seeded %s: scenario set %s, %d sessions, %d messages of %d bytes, in %s\n", *dir, memprof.ScenarioSetVersion,
		len(memprof.SeedSessions(p)), n, p.MessageBytes, time.Since(start).Round(time.Millisecond))
	return 0, nil
}

func snapshotCmd(args []string) (int, error) {
	fs := flag.NewFlagSet("snapshot", flag.ContinueOnError)
	addr := fs.String("addr", "", "the profiling instance's listener, 127.0.0.1:<port> (endpoint.json says it)")
	out := fs.String("out", "", "the directory to write the snapshot to")
	name := fs.String("name", "", "the snapshot's name, as before-open")
	gc := fs.Bool("gc", false, "collect garbage first: in-use values are current, but the collection changes the process")
	if _, err := parse(fs, args, 0, ""); err != nil {
		return 3, err
	}
	if *addr == "" || *out == "" || *name == "" {
		return 3, errors.New("-addr, -out and -name are required")
	}
	host, _, _ := strings.Cut(*addr, ":")
	if host != "127.0.0.1" && host != "localhost" && !strings.HasPrefix(*addr, "[::1]") {
		return 3, memprof.ErrNotLoopback
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	m, err := memprof.FetchSnapshot(ctx, &http.Client{}, "http://"+*addr, *out, *name, *gc)
	if err != nil {
		return 3, err
	}
	fmt.Printf("%s (%s, pid %d, run %s, gc %v)\n", filepath.Join(*out, m.File), memprof.FormatBytes(m.Bytes), m.PID, m.RunID, m.GC)
	return 0, nil
}

func diffCmd(args []string) (int, error) {
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	top := fs.Int("top", 20, "how many functions to list per value")
	cum := fs.Bool("cum", false, "count every function on the stack, not only the one that allocated")
	asJSON := fs.Bool("json", false, "write JSON")
	files, err := parse(fs, args, 2, "<base.pb.gz> <new.pb.gz>")
	if err != nil {
		return 3, err
	}
	d, err := memprof.DiffFiles(files[0], files[1], *top, *cum)
	if err != nil {
		return 3, err
	}
	if *asJSON {
		return 0, writeJSON(d)
	}
	d.WriteText(os.Stdout)
	return 0, nil
}

func reportCmd(args []string) (int, error) {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	out := fs.String("o", "", "the report's file (report.html in the run directory by default)")
	maxPoints := fs.Int("max-points", memprof.DefaultMaxPoints, "points drawn per chart at most")
	dirs, err := parse(fs, args, 1, "<run directory>")
	if err != nil {
		return 3, err
	}
	r, err := memprof.LoadRun(dirs[0])
	if err != nil {
		return 3, err
	}
	if *out == "" {
		*out = filepath.Join(dirs[0], "report.html")
	}
	f, err := os.Create(*out)
	if err != nil {
		return 3, err
	}
	if err := memprof.WriteReport(f, memprof.Analyze(r), *maxPoints); err != nil {
		f.Close()
		return 3, err
	}
	if err := f.Close(); err != nil {
		return 3, err
	}
	for _, p := range r.Problems {
		fmt.Fprintln(os.Stderr, "not read: "+p)
	}
	fmt.Println(*out)
	return 0, nil
}

func compareCmd(args []string) (int, error) {
	fs := flag.NewFlagSet("compare", flag.ContinueOnError)
	thresholds := fs.String("thresholds", "", "a JSON file of thresholds by metric (the defaults otherwise)")
	metrics := fs.String("metrics", "", "the metrics to compare, separated by commas (the defaults otherwise)")
	asJSON := fs.Bool("json", false, "write JSON")
	dirs, err := parse(fs, args, 2, "<baseline run> <candidate run>")
	if err != nil {
		return 3, err
	}
	th := memprof.DefaultThresholds
	if *thresholds != "" {
		if th, err = memprof.ReadThresholds(*thresholds); err != nil {
			return 3, err
		}
	}
	var ms []string
	for m := range strings.SplitSeq(*metrics, ",") {
		if m = strings.TrimSpace(m); m != "" {
			ms = append(ms, m)
		}
	}
	base, err := memprof.LoadRun(dirs[0])
	if err != nil {
		return 3, fmt.Errorf("baseline: %w", err)
	}
	cand, err := memprof.LoadRun(dirs[1])
	if err != nil {
		return 3, fmt.Errorf("candidate: %w", err)
	}
	c := memprof.Compare(base, cand, th, ms)
	if *asJSON {
		if err := writeJSON(c); err != nil {
			return 3, err
		}
	} else {
		c.WriteText(os.Stdout)
	}
	switch c.Verdict {
	case memprof.VerdictPass:
		return 0, nil
	case memprof.VerdictWarn:
		return 1, nil
	}
	return 2, nil
}

func writeJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
