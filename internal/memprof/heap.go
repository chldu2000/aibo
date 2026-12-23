package memprof

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"sort"
	"strings"
	"time"
)

// SnapshotMeta is what a heap snapshot's .json beside it says.
type SnapshotMeta struct {
	// Number orders a directory's snapshots; File is the profile's name.
	Number int       `json:"number"`
	Name   string    `json:"name"`
	File   string    `json:"file"`
	Time   time.Time `json:"time"`
	// GC is set when a collection ran just before: in-use figures are then
	// current, and the collection itself changed what the process holds.
	GC           bool      `json:"gc"`
	RunID        string    `json:"run_id,omitempty"`
	PID          int       `json:"pid,omitempty"`
	ProcessStart time.Time `json:"process_start"`
	Build        Build     `json:"build"`
	Platform     Platform  `json:"platform"`
	// Source is "process" for a snapshot the process wrote itself, else
	// the address it came from.
	Source string `json:"source"`
	Bytes  int64  `json:"bytes"`
}

// Info is what a profiling instance says of itself (GET /memprof/info),
// for snapshots it does not write itself.
type Info struct {
	RunID        string    `json:"run_id"`
	PID          int       `json:"pid"`
	ProcessStart time.Time `json:"process_start"`
	Build        Build     `json:"build"`
	Platform     Platform  `json:"platform"`
}

// CurrentInfo describes this process.
func CurrentInfo(runID string, build Build) Info {
	return Info{RunID: runID, PID: os.Getpid(), ProcessStart: processStart, Build: build, Platform: CurrentPlatform()}
}

// ErrBadSnapshotName is returned for a name with nothing usable in it.
var ErrBadSnapshotName = errors.New("memprof: a snapshot needs a name of letters, digits, '.', '-' or '_'")

// snapshotName keeps what of a name is safe in a file name.
func snapshotName(name string) (string, error) {
	var b strings.Builder
	for _, r := range strings.TrimSpace(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	s := strings.Trim(b.String(), "._")
	if s == "" || len(s) > 80 {
		return "", ErrBadSnapshotName
	}
	return s, nil
}

// WriteSnapshot writes this process's heap profile to dir as a new
// numbered snapshot; gc collects first.
func WriteSnapshot(dir, name string, gc bool, info Info) (SnapshotMeta, error) {
	if gc {
		runtime.GC()
	}
	var buf bytes.Buffer
	if err := pprof.Lookup("heap").WriteTo(&buf, 0); err != nil {
		return SnapshotMeta{}, err
	}
	return saveSnapshot(dir, name, gc, info, "process", buf.Bytes())
}

// FetchSnapshot asks the profiling instance at base (http://127.0.0.1:port)
// for its heap profile, and saves it to dir as a new numbered snapshot.
// Nothing is saved when the instance cannot be reached or sends what is
// not a heap profile.
func FetchSnapshot(ctx context.Context, client *http.Client, base, dir, name string, gc bool) (SnapshotMeta, error) {
	if _, err := snapshotName(name); err != nil {
		return SnapshotMeta{}, err
	}
	var info Info
	b, err := get(ctx, client, base+"/memprof/info")
	if err == nil {
		err = json.Unmarshal(b, &info)
	}
	if err != nil {
		return SnapshotMeta{}, fmt.Errorf("asking %s what it is (is it a profiling build of aibo?): %w", base, err)
	}
	url := base + "/debug/pprof/heap"
	if gc {
		url += "?gc=1"
	}
	if b, err = get(ctx, client, url); err != nil {
		return SnapshotMeta{}, fmt.Errorf("fetching the heap profile: %w", err)
	}
	if _, err := ParseProfile(b); err != nil {
		return SnapshotMeta{}, fmt.Errorf("%s sent no heap profile: %w", base, err)
	}
	return saveSnapshot(dir, name, gc, info, base, b)
}

func get(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<30))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s %s", url, resp.Status, strings.TrimSpace(string(b)))
	}
	return b, nil
}

// saveSnapshot writes data as the next number in dir, never over a file
// already there.
func saveSnapshot(dir, name string, gc bool, info Info, source string, data []byte) (SnapshotMeta, error) {
	safe, err := snapshotName(name)
	if err != nil {
		return SnapshotMeta{}, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return SnapshotMeta{}, err
	}
	existing, _ := ListSnapshots(dir)
	n := len(existing) + 1
	for ; ; n++ {
		file := fmt.Sprintf("%03d-%s.pb.gz", n, safe)
		f, err := os.OpenFile(filepath.Join(dir, file), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return SnapshotMeta{}, err
		}
		_, werr := f.Write(data)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			os.Remove(f.Name())
			return SnapshotMeta{}, werr
		}
		m := SnapshotMeta{Number: n, Name: name, File: file, Time: time.Now(), GC: gc, RunID: info.RunID, PID: info.PID,
			ProcessStart: info.ProcessStart, Build: info.Build, Platform: info.Platform, Source: source, Bytes: int64(len(data))}
		if err := writeJSON(filepath.Join(dir, strings.TrimSuffix(file, ".pb.gz")+".json"), m); err != nil {
			return m, err
		}
		return m, nil
	}
}

// ListSnapshots lists the snapshots in dir by number. A profile without its
// .json is listed with what its name says.
func ListSnapshots(dir string) ([]SnapshotMeta, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []SnapshotMeta
	for _, e := range entries {
		file, ok := strings.CutSuffix(e.Name(), ".pb.gz")
		if !ok || e.IsDir() {
			continue
		}
		var m SnapshotMeta
		if b, err := os.ReadFile(filepath.Join(dir, file+".json")); err == nil {
			_ = json.Unmarshal(b, &m)
		}
		m.File = e.Name()
		if m.Number == 0 {
			fmt.Sscanf(file, "%d-", &m.Number)
		}
		if m.Name == "" {
			_, m.Name, _ = strings.Cut(file, "-")
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out, nil
}

// ReadSnapshotMeta reads the .json beside a profile; ok is false without
// one.
func ReadSnapshotMeta(profile string) (m SnapshotMeta, ok bool) {
	b, err := os.ReadFile(strings.TrimSuffix(profile, ".pb.gz") + ".json")
	if err != nil || json.Unmarshal(b, &m) != nil {
		return SnapshotMeta{}, false
	}
	return m, true
}
