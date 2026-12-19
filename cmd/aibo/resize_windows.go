//go:build memprof

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
	"unsafe"

	"github.com/chldu2000/aibo/internal/memprof"
	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
)

type geometry struct {
	Width, Height int32
	DPI           uintptr
	State         string
}

func (g geometry) validStep(prev geometry, state string, target [2]int, info memprof.ProbeInfo) (limited, valid bool) {
	if g.State != state || g.DPI == 0 || g.DPI != info.DPI {
		return false, false
	}
	if state == "minimized" {
		return false, true
	}
	if g.Width <= 0 || g.Height <= 0 {
		return false, false
	}
	if target[0] > 0 {
		limited = int(g.Width) != target[0] || int(g.Height) != target[1]
		return limited, !limited || prev != g
	}
	return false, state == "maximized" || g.Width == info.Width && g.Height == info.Height
}

func inspectWindow(w *mygo.Window) (g geometry) {
	mygo.RunOnMain(func() {
		if w == nil || w.IsDestroyed() {
			return
		}
		h := w.NativeHandle()
		u := windows.NewLazySystemDLL("user32.dll")
		var r [4]int32
		ok, _, _ := u.NewProc("GetClientRect").Call(h, uintptr(unsafe.Pointer(&r)))
		if ok == 0 {
			return
		}
		g = geometry{r[2], r[3], 0, "normal"}
		g.DPI, _, _ = u.NewProc("GetDpiForWindow").Call(h)
		if w.IsMinimized() {
			g.State = "minimized"
		} else if w.IsMaximized() {
			g.State = "maximized"
		}
	})
	return
}

type resizeRow struct {
	geometry
	Round   int
	Step    string
	Limited bool
}

func resizeProbe(p *memprof.Session, info memprof.ProbeInfo, w *mygo.Window) error {
	rounds, err := strconv.Atoi(os.Getenv("AIBO_MEMPROF_RESIZE"))
	if err != nil || rounds < 1 || rounds > 100 || w == nil {
		return fmt.Errorf("invalid resize request")
	}
	original := w.Bounds()
	var rows []resizeRow
	for round := 1; round <= rounds; round++ {
		for _, step := range []string{"800", "1280", "1920", "max", "original", "min", "restore"} {
			target := map[string][2]int{"800": {800, 600}, "1280": {1280, 720}, "1920": {1920, 1080}}[step]
			prev := inspectWindow(w)
			state := "normal"
			switch step {
			case "max":
				w.Maximize()
				state = "maximized"
			case "original":
				w.Unmaximize()
				time.Sleep(300 * time.Millisecond)
				w.SetBounds(original)
			case "min":
				w.Minimize()
				state = "minimized"
			case "restore":
				w.Restore()
			default:
				if prev.DPI == 0 {
					return fmt.Errorf("missing window")
				}
				w.SetContentSize((target[0]*96+int(prev.DPI)/2)/int(prev.DPI), (target[1]*96+int(prev.DPI)/2)/int(prev.DPI))
			}
			var g geometry
			var since time.Time
			deadline := time.Now().Add(21 * time.Second)
			for {
				time.Sleep(200 * time.Millisecond)
				next := inspectWindow(w)
				if next != g {
					g = next
					since = time.Now()
				}
				if time.Now().After(deadline) {
					return fmt.Errorf("unstable %s: %+v", step, g)
				}
				if g.State == state && g.DPI == info.DPI && time.Since(since) >= 15*time.Second {
					break
				}
			}
			limited, valid := g.validStep(prev, state, target, info)
			if !valid {
				return fmt.Errorf("resize failed %s: %+v", step, g)
			}
			name := fmt.Sprintf("r%d-%s", round, step)
			if err := memprof.ProbePair(p, info, name+"-", name); err != nil {
				return err
			}
			rows = append(rows, resizeRow{g, round, step, limited})
			b, err := json.Marshal(rows)
			if err != nil {
				return err
			}
			if err = os.WriteFile(filepath.Join(p.Sampler.Dir(), "resize.json"), b, 0600); err != nil {
				return err
			}
		}
	}
	return nil
}
