//go:build memprof

package main

import (
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/memprof"
)

func TestProbeStream(t *testing.T) {
	text := strings.Repeat("x", responseSize)
	if checkStream(text, 400, 400, true) != nil {
		t.Fatal("complete stream rejected")
	}
	if checkStream(text, 399, 400, true) == nil || checkStream(text[:100], 400, 400, true) == nil || checkStream(text, 400, 400, false) == nil || checkStream("y"+text[1:], 400, 400, true) == nil {
		t.Fatal("bad stream accepted")
	}
	s := streamProbe{laidOut: make(chan struct{})}
	for _, length := range []int{0, 512, 512, 2048, 2048, responseSize} {
		s.recordUpdate(length)
	}
	if s.updates != 3 {
		t.Fatal(s.updates)
	}
	if s.waitLayout(time.Millisecond) == nil {
		t.Fatal("missing layout accepted")
	}
	close(s.laidOut)
	if err := s.waitLayout(time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestProbeResize(t *testing.T) {
	info := memprof.ProbeInfo{Width: 1164, Height: 771, DPI: 96}
	prev := geometry{1164, 771, 96, "normal"}
	target := [2]int{1920, 1080}
	for _, g := range []geometry{{}, prev, {800, 600, 96, "minimized"}, {1920, 1080, 144, "normal"}} {
		if _, ok := g.validStep(prev, "normal", target, info); ok {
			t.Fatal(g)
		}
	}
	small := geometry{1280, 720, 96, "normal"}
	if limited, ok := small.validStep(prev, "normal", target, info); !limited || !ok {
		t.Fatal("constraint missing")
	}
	if _, ok := small.validStep(prev, "normal", [2]int{}, info); ok {
		t.Fatal("bad restore accepted")
	}
	if _, ok := prev.validStep(small, "normal", [2]int{}, info); !ok {
		t.Fatal("restore rejected")
	}
}
