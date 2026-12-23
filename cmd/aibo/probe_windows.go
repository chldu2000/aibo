//go:build memprof

package main

import (
	"crypto/sha256"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"github.com/chldu2000/aibo/internal/memprof"
	"github.com/chldu2000/aibo/internal/shell"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"golang.org/x/sys/windows"
)

var probeKind = os.Getenv("AIBO_MEMPROF_PROBE")
var probeReady = make(chan struct{})

// Require a second frame: the first View call precedes layout and paint.
func probeView(v func(*ui.Context)) func(*ui.Context) {
	if probeKind == "" {
		return v
	}
	if probeKind == "retention" {
		return retentionView(v)
	}
	frames := 0
	return func(c *ui.Context) {
		v(c)
		frames++
		switch frames {
		case 1:
			c.After(30 * time.Millisecond)
		case 2:
			close(probeReady)
		}
	}
}

func startProbe(p *memprof.Session) bool {
	if probeKind == "" {
		return false
	}
	if p == nil || !isolatedProfile() || filepath.Clean(os.Getenv("AIBO_DATA_DIR")) != filepath.Join(p.Sampler.Dir(), "data") {
		log.Fatal("probe requires isolated data")
	}
	info := memprof.ProbeInfo{Kind: probeKind, PID: os.Getpid(), RunID: p.Sampler.RunID()}
	var wb *workbench.Workbench
	var err error
	var view = func(*ui.Context) {}
	switch probeKind {
	case "stream":
		view = streamExperiment.view
	case "retention", "aibo-empty":
		if os.Getenv(scenarioEnv) != "cold-start" {
			log.Fatal("expected isolated scenario")
		}
		if probeKind == "retention" {
			if os.Getenv("AIBO_MEMPROF_AGE_HISTORY") == "1" {
				probeNow = retentionNow
			}
			if err := seedRetention(os.Getenv("AIBO_DATA_DIR")); err != nil {
				log.Fatal(err)
			}
		}
		return false // normal startup, with only the fake Agent
	case "go-idle":
		measureProbe(p, info, nil)
	case "mygo-window":
	case "mygo-text", "mygo-widgets":
		view = func(c *ui.Context) {
			ui.Text(c, "aibo")
			if probeKind == "mygo-widgets" {
				ui.Button(c, "Open")
				ui.Button(c, "Close")
			}
		}
	case "aibo-shell":
		wb, err = workbench.Open(workbench.Options{DataDir: os.Getenv("AIBO_DATA_DIR"), TrackMemory: true})
		if err != nil {
			log.Fatal(err)
		}
		profiledBench.Store(wb)
	case "plain", "reply":
		n, e := strconv.Atoi(os.Getenv("AIBO_MEMPROF_BYTES"))
		if e != nil || n < 0 || n > 256<<10 {
			log.Fatal("invalid text length")
		}
		text := strings.Repeat("x", n)
		info.Bytes = n
		info.SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
		reply := shell.ProbeReply(text)
		view = func(c *ui.Context) {
			info.FontSize = c.Theme().FontSize
			ui.Column(c).Width(720).Children(func() {
				if probeKind == "reply" {
					reply(c)
				} else if n > 0 {
					ui.Text(c, text).FontSize(info.FontSize)
				}
			})
		}
	default:
		log.Fatal("unknown probe")
	}
	if probeKind != "go-idle" {
		mygo.App.WhenReady(func() {
			a := &app{prof: p, wb: wb}
			if wb != nil {
				a.sh = shell.New(wb, shell.Options{})
				a.win.Store(newShellWindow(a.sh, "aibo", 1180, 780))
			} else {
				a.win.Store(mygo.NewWindow(mygo.WindowOptions{Title: "aibo probe", Width: 1180, Height: 780,
					TitleBarStyle: mygo.TitleBarHiddenInset, HideWindowButtons: true, Transparent: true, Vibrancy: mygo.VibrancyMica, Content: ui.View(probeView(view))}))
			}
			go func() {
				<-probeReady
				mygo.RunOnMain(func() { infoCopy := info; go measureProbe(p, infoCopy, a) })
			}()
		})
		err = mygo.App.Run()
	}
	if e := stopProfiling(p); e != nil {
		log.Fatal(e)
	}
	if wb != nil {
		if e := wb.Close(); e != nil {
			log.Fatal(e)
		}
	}
	if err != nil {
		log.Fatal(err)
	}
	return true
}

func finishProbe(a *app, p *memprof.Session) bool {
	if probeKind != "aibo-empty" && probeKind != "retention" {
		return false
	}
	go func() {
		<-probeReady
		measureProbe(p, memprof.ProbeInfo{Kind: probeKind, PID: os.Getpid(), RunID: p.Sampler.RunID()}, a)
	}()
	return true
}

func measureProbe(p *memprof.Session, info memprof.ProbeInfo, a *app) {
	if a != nil {
		mygo.RunOnMain(func() {
			hwnd := a.win.Load().NativeHandle()
			user := windows.NewLazySystemDLL("user32.dll")
			var rect [4]int32
			ok, _, _ := user.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&rect)))
			info.DPI, _, _ = user.NewProc("GetDpiForWindow").Call(hwnd)
			info.Width, info.Height = rect[2], rect[3]
			if ok == 0 || info.DPI == 0 || info.Width <= 0 || info.Height <= 0 {
				log.Fatal("invalid client geometry")
			}
		})
	}
	var err error
	if info.Kind == "retention" {
		err = runRetention(a, p, info)
	} else if info.Kind == "stream" {
		err = streamExperiment.run(p, info, a.win.Load())
	} else {
		err = memprof.MeasureProbe(p, info)
	}
	if err != nil {
		log.Fatal(err)
	}
	if os.Getenv("AIBO_MEMPROF_RESIZE") != "" {
		if err := resizeProbe(p, info, a.win.Load()); err != nil {
			log.Fatal(err)
		}
	}
	if a != nil {
		mygo.RunOnMain(func() { a.quitting.Store(true); mygo.App.Quit() })
	}
}
