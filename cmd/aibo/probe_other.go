//go:build memprof && !windows

package main

import "github.com/chldu2000/aibo/internal/memprof"

func finishProbe(*app, *memprof.Session) bool { return false }
