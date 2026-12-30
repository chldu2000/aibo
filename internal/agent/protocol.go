package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Which version of its protocol an Agent is spoken to in, for the protocols
// that have more than one.

// VersionError: no version of the protocol both sides may use. It is wrapped
// with ErrStartFailed.
type VersionError struct {
	// Requested is the version aibo asked for last.
	Requested int
	// Peer are the versions the Agent reported: the one it answered with, or
	// all it supports when it told those. Empty when it told none.
	Peer []int
	// Before is what came of an earlier handshake of the same connection,
	// "" without one.
	Before string
}

func (e *VersionError) Error() string {
	peer := "none"
	if len(e.Peer) > 0 {
		peer = strings.Trim(fmt.Sprint(e.Peer), "[]")
	}
	s := fmt.Sprintf("no common protocol version: requested %d, the Agent reported %s", e.Requested, peer)
	if e.Before != "" {
		s += " (before: " + e.Before + ")"
	}
	return s
}

// Speaks reports whether the Agent said it supports version v.
func (e *VersionError) Speaks(v int) bool { return slices.Contains(e.Peer, v) }

// Appender is an optional Session capability: input handed over while a turn
// runs, which the Agent takes in its own time: into the work at hand, or as
// work of its own after it. Which kinds of input can, InputDeclarer says
// (InputSupport.WhileRunning).
type Appender interface {
	// Append hands input over while a turn runs; without one it fails with
	// ErrNoTurnToSteer, the input undelivered. Its errors, and what it means
	// when it returns nil, are as Steerer's. Delivered says the Agent has it
	// in the work that ran, not that it is part of the turn. TurnStarted says
	// that it began work of its own. It can be a long time until either comes:
	// the Agent may hold the input until its work ends.
	Append(ctx context.Context, turn Turn) error
}

// ErrInputDropped: the Agent let go of input it held without taking it, as
// when its work is stopped.
var ErrInputDropped = errors.New("the Agent dropped the message without taking it")
