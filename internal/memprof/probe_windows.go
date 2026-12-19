//go:build memprof

package memprof

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// ProbeInfo identifies the isolated process and its layout conditions.
type ProbeInfo struct {
	Kind, RunID, SHA256 string
	PID, Bytes          int
	Width, Height       int32
	DPI                 uintptr
	FontSize            float32
}

func saveProbe(dir, name string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, name+".json"), data, 0600)
	}
	return err
}

// MeasureProbe records the two phase samples, their regions and a GC heap.
func MeasureProbe(p *Session, info ProbeInfo) error {
	sm := p.Sampler
	if err := saveProbe(sm.Dir(), "probe", info); err != nil {
		return err
	}
	if _, err := sm.Mark(PhaseMark, "ready", ""); err != nil {
		return err
	}
	if info.Kind != "plain" && info.Kind != "reply" {
		time.Sleep(15 * time.Second)
	}
	return ProbePair(p, info, "", "steady")
}

func ProbePair(p *Session, info ProbeInfo, prefix, name string) error {
	sm := p.Sampler
	for _, suffix := range []string{"before", "after"} {
		phase := prefix + suffix
		if suffix == "after" {
			if _, err := TakeSnapshot(sm, name, true, p.Build); err != nil {
				return err
			}
		}
		mark, err := sm.Mark(PhaseMark, phase, "")
		if err != nil {
			return err
		}
		at := time.Now().UTC()
		r, err := QueryRegions(uint32(info.PID))
		reason := ""
		if err != nil {
			reason = err.Error()
		}
		if err := saveProbe(sm.Dir(), "regions-"+phase, struct {
			RunID     string
			PID       int
			Phase     string
			SampleSeq int64
			Time      time.Time
			Bytes     *Regions
			Error     string
		}{info.RunID, info.PID, phase, mark.SampleSeq, at, r, reason}); err != nil {
			return err
		}
	}
	return nil
}
