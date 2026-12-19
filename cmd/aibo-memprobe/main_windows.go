//go:build memprof

// Command aibo-memprobe measures a Go process with the sampler but without
// MyGO, SQLite, or the application's package initialization.
package main

import (
	"log"
	"os"

	"github.com/chldu2000/aibo/internal/memprof"
)

func main() {
	p, err := memprof.Launch(memprof.LaunchOptions{})
	if err != nil || p == nil {
		log.Fatalf("need an isolated sampling directory: %v", err)
	}
	if err := memprof.MeasureProbe(p, memprof.ProbeInfo{Kind: "go-only", PID: os.Getpid(), RunID: p.Sampler.RunID()}); err != nil {
		log.Fatal(err)
	}
	if err := p.Stop(); err != nil {
		log.Fatal(err)
	}
}
