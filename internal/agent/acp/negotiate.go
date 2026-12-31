package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/chldu2000/aibo/internal/agent"
)

// Which version of ACP a connection speaks. Every connection, a probe's too,
// shakes hands for itself, and keeps the version it agreed on.

// Policy is which versions an Agent may be spoken to in.
type Policy string

const (
	// PolicyV1 speaks v1 only. It is what "" means, while v2 is a preview.
	PolicyV1 Policy = "v1"
	// PolicyV2 speaks v2 only.
	PolicyV2 Policy = "v2"
	// PolicyAuto asks for v2, and connects again in v1 when the Agent says
	// that is what it speaks.
	PolicyAuto Policy = "auto"
)

// SetPolicy sets the versions the connections to come may use. The lists
// learned before are dropped: another version may tell others.
func (a *Agent) SetPolicy(p Policy) {
	a.mu.Lock()
	changed := a.policy != p
	a.policy = p
	a.mu.Unlock()
	if changed {
		a.forget()
	}
}

// Negotiated is what the last handshake that succeeded agreed on. It is for
// showing only: each session goes by its own.
type Negotiated struct {
	Version int
	// Probe is set when it was the lists' probe, not a session.
	Probe bool
}

// Negotiated returns the last agreed handshake; ok is false before one.
func (a *Agent) Negotiated() (n Negotiated, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.negotiated, a.negotiated.Version != 0
}

// offers are what an Agent declared in its handshake, of what aibo uses,
// whichever version told it.
type offers struct {
	image, httpMCP       bool
	resume, load, delete bool
	list                 bool    // v1 only, as histories are read
	program              program // v1 only
}

// declined marks the error of a v2 handshake that shows the Agent speaks v1:
// the only one that is tried again in v1.
type declined struct{ err error }

func (d *declined) Error() string { return d.err.Error() }
func (d *declined) Unwrap() error { return d.err }

// connect starts the Agent's process in dir and agrees on a version. With
// PolicyAuto it can take two processes, never more: an Agent that answers v1
// to a request in v2's words has not read them, and need not take a second
// initialize. No session exists before connect returns.
func (a *Agent) connect(ctx context.Context, dir string, probe bool) (*session, offers, error) {
	a.mu.Lock()
	policy := a.policy
	a.mu.Unlock()
	version := 1
	if policy == PolicyV2 || policy == PolicyAuto {
		version = 2
	}
	s, can, err := a.dial(ctx, dir, version, probe)
	var old *declined
	if policy != PolicyAuto || !errors.As(err, &old) {
		return s, can, err
	}
	before := old.err.Error()
	s, can, err = a.dial(ctx, dir, 1, probe)
	var mismatch *agent.VersionError
	switch {
	case err == nil:
		s.log.Info("ACP fell back to v1")
	case errors.As(err, &mismatch):
		mismatch.Before = before
	default:
		err = fmt.Errorf("%w (before, in ACP v2: %s)", err, before)
	}
	return s, can, err
}

// dial starts a process and shakes hands with it in version alone.
func (a *Agent) dial(ctx context.Context, dir string, version int, probe bool) (*session, offers, error) {
	s, err := a.launch(dir)
	if err != nil {
		return nil, offers{}, err
	}
	shake := s.handshake
	if version == 2 {
		shake = s.handshakeV2
	}
	can, err := shake(ctx)
	if err != nil {
		s.Close()
		return nil, offers{}, err
	}
	s.log.Info("ACP negotiated", "version", version, "probe", probe)
	a.mu.Lock()
	a.negotiated = Negotiated{Version: version, Probe: probe}
	a.mu.Unlock()
	return s, can, nil
}

// handshake agrees on ACP v1 and returns what the Agent can do.
func (s *session) handshake(ctx context.Context) (offers, error) {
	var can offers
	caps := object{"elicitation": object{"form": object{}}}
	if s.clientMeta != nil {
		caps["_meta"] = s.clientMeta
	}
	params := object{"protocolVersion": 1, "clientCapabilities": caps, "clientInfo": object{"name": "aibo", "version": "1"}}
	err := s.call(ctx, "initialize", params, func(raw json.RawMessage) error {
		var hello struct {
			ProtocolVersion   int
			AgentCapabilities capabilities
		}
		if err := json.Unmarshal(raw, &hello); err != nil {
			return err
		}
		if hello.ProtocolVersion != 1 {
			return &agent.VersionError{Requested: 1, Peer: []int{hello.ProtocolVersion}}
		}
		c := hello.AgentCapabilities
		can = offers{image: c.PromptCapabilities.Image, httpMCP: c.MCPCapabilities.HTTP, load: c.LoadSession,
			resume: c.SessionCapabilities.Resume != nil, delete: c.SessionCapabilities.Delete != nil,
			list: c.SessionCapabilities.List != nil, program: programOf(raw, s.releaseDir)}
		return nil
	})
	return can, handshakeError(1, err)
}

// errNoSessions: the Agent speaks v2, but keeps no sessions.
var errNoSessions = errors.New("the ACP agent does not support sessions")

// handshakeV2 agrees on ACP v2 and returns what the Agent can do.
func (s *session) handshakeV2(ctx context.Context) (offers, error) {
	var can offers
	caps := object{"elicitation": object{"form": object{}}}
	if s.clientMeta != nil {
		caps["_meta"] = s.clientMeta
	}
	params := object{"protocolVersion": 2, "capabilities": caps, "info": object{"name": "aibo", "title": "aibo", "version": "1"}}
	err := s.call(ctx, "initialize", params, func(raw json.RawMessage) error {
		// Only the version first: the rest is in the words of that version.
		var chosen struct{ ProtocolVersion int }
		if err := json.Unmarshal(raw, &chosen); err != nil {
			return err
		}
		switch chosen.ProtocolVersion {
		case 2:
		case 1:
			return &declined{&agent.VersionError{Requested: 2, Peer: []int{1}}}
		default:
			return &agent.VersionError{Requested: 2, Peer: []int{chosen.ProtocolVersion}}
		}
		// What is there is supported, whatever it holds; null is not there.
		var hello struct {
			Capabilities struct {
				Session *struct {
					Prompt struct{ Image *struct{} }
					MCP    struct{ HTTP *struct{} }
					Delete *struct{}
				}
			}
		}
		if err := json.Unmarshal(raw, &hello); err != nil {
			return err
		}
		c := hello.Capabilities.Session
		if c == nil {
			return errNoSessions
		}
		can = offers{image: c.Prompt.Image != nil, httpMCP: c.MCP.HTTP != nil, resume: true, delete: c.Delete != nil}
		// Here, on the reader, so that the next message is read as v2's.
		s.mu.Lock()
		s.v2 = newLifecycle()
		s.mu.Unlock()
		return nil
	})
	return can, handshakeError(2, err)
}

// handshakeError words why initialize failed, telling a missing common
// version from all else.
func handshakeError(version int, err error) error {
	if err == nil {
		return nil
	}
	var rpc *rpcError
	if errors.As(err, &rpc) {
		switch {
		case rpc.Code == codeUnsupportedVersion:
			var data struct{ Supported []int }
			json.Unmarshal(rpc.Data, &data)
			err = &agent.VersionError{Requested: version, Peer: data.Supported}
		case version == 2 && rejectsFormat(rpc):
			err = &declined{err}
		}
	}
	return fmt.Errorf("%w: initialize: %w", agent.ErrStartFailed, err)
}

// rejectsFormat reports whether an Agent refused v2's initialize for lack of
// what only v1's has: one that checks the parameters before the version. Any
// other invalid parameter is not explained, and not tried again.
func rejectsFormat(e *rpcError) bool {
	if e.Code != codeInvalidParams {
		return false
	}
	said := e.Message + " " + string(e.Data)
	return strings.Contains(said, "clientCapabilities") || strings.Contains(said, "clientInfo")
}
