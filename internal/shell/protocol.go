package shell

import (
	"fmt"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agents"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

// Which versions of ACP an Agent is spoken to in: chosen in its form, and
// shown on its card with what came of it.

var policies = []struct {
	policy agents.Policy
	name   func() string
}{
	{agents.PolicyV1, locales.ProtocolV1},
	{agents.PolicyV2, locales.ProtocolV2},
	{agents.PolicyAuto, locales.ProtocolAuto},
}

// policyName names a policy; one not chosen is v1.
func policyName(p agents.Policy) string {
	for _, x := range policies {
		if x.policy == p {
			return x.name()
		}
	}
	return locales.ProtocolV1()
}

// protocolField chooses the policy of an Agent's form. One left alone stays
// unset, for the default to apply.
func protocolField(c *ui.Context, f *agentForm) {
	field(c, locales.AgentProtocol(), locales.AgentProtocolHint(), func() {
		var names []string
		for _, x := range policies {
			names = append(names, x.name())
		}
		cur := policyName(f.protocol)
		if ui.Select(c, &cur, names).Label(locales.AgentProtocol()).Disabled(f.saving).Changed() {
			for _, x := range policies {
				if x.name() == cur {
					f.protocol = x.policy
				}
			}
		}
	})
}

// protocolLine shows an ACP Agent's policy, the version last agreed on, and
// which connection told it.
func (s *Shell) protocolLine(c *ui.Context, kind agent.Kind) {
	p, ok := s.opts.Agents.Protocol(kind)
	if !ok {
		return
	}
	line, version := locales.ProtocolLine(policyName(p.Policy)), fmt.Sprint(p.Version)
	switch {
	case p.Version == 0:
		line = locales.ProtocolNone(line)
	case p.Probe:
		line = locales.ProtocolProbed(line, version)
	default:
		line = locales.ProtocolSession(line, version)
	}
	ui.Text(c, line).FontSize(12).TextColor(c.Theme().TextMuted)
}
