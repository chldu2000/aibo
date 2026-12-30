package codex

import "github.com/chldu2000/aibo/internal/agent"

// InputSupport: turn/start, review/start and thread/start ("/clear") are
// answered once Codex has the input. Steering is not wired yet.
func (s *session) InputSupport() map[agent.InputKind]agent.InputSupport {
	acked := agent.InputSupport{Acknowledged: true}
	return map[agent.InputKind]agent.InputSupport{
		agent.InputText: acked, agent.InputFile: acked, agent.InputImage: acked, agent.InputCommand: acked,
	}
}
