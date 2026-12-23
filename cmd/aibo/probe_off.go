//go:build !windows || !memprof

package main

import (
	"github.com/chldu2000/aibo/internal/memprof"
	"github.com/egoist/mygo/ui"
)

func startProbe(*memprof.Session) bool                { return false }
func probeView(v func(*ui.Context)) func(*ui.Context) { return v }
