package agents

import (
	"errors"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/acp"
)

// Policy is which versions of ACP an Agent may be spoken to in
// (ACPConfig.Protocol).
type Policy = acp.Policy

const (
	PolicyV1   = acp.PolicyV1
	PolicyV2   = acp.PolicyV2
	PolicyAuto = acp.PolicyAuto
)

// ErrInvalidProtocol: ACPConfig.Protocol is no Policy.
var ErrInvalidProtocol = errors.New("the protocol must be v1, v2 or auto")

// Protocol is how aibo speaks to an ACP Agent.
type Protocol struct {
	Policy Policy
	// Version is what the last handshake that succeeded agreed on, 0 before
	// one, and Probe is set when that was the probe for the Agent's models
	// and modes. A session goes by its own handshake.
	Version int
	Probe   bool
}

// Protocol returns how aibo speaks to an ACP Agent; ok is false for any other.
func (r *Registry) Protocol(kind agent.Kind) (p Protocol, ok bool) {
	r.mu.Lock()
	c, ok := r.configs[kind]
	a := r.acp[kind]
	r.mu.Unlock()
	if !ok || a == nil {
		return Protocol{}, false
	}
	p.Policy = c.Protocol
	if p.Policy == "" {
		p.Policy = PolicyV1
	}
	n, _ := a.Negotiated()
	p.Version, p.Probe = n.Version, n.Probe
	return p, true
}
