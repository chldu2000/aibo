package codex

import (
	"context"
	"encoding/json"

	"github.com/chldu2000/aibo/internal/agent"
)

type collaborationMode struct {
	Mode     string                `json:"mode"`
	Settings collaborationSettings `json:"settings"`
}

type collaborationSettings struct {
	Model                 string  `json:"model"`
	Effort                *string `json:"reasoning_effort"`
	DeveloperInstructions *string `json:"developer_instructions"`
}

func (a *Agent) CollaborationModes(ctx context.Context) ([]agent.CollaborationMode, error) {
	srv, err := a.server(ctx)
	if err != nil {
		return nil, err
	}
	var res struct {
		Data []struct {
			Name string `json:"name"`
			Mode string `json:"mode"`
		} `json:"data"`
	}
	if err := srv.call(ctx, "collaborationMode/list", struct{}{}, &res); err != nil {
		return nil, err
	}
	var modes []agent.CollaborationMode
	for _, m := range res.Data {
		if m.Mode != "" {
			modes = append(modes, agent.CollaborationMode{ID: m.Mode, Name: m.Name, Default: m.Mode == "default"})
		}
	}
	return modes, nil
}

func resumedCollaborationMode(raw json.RawMessage) string {
	var res struct {
		Collaboration collaborationMode `json:"collaborationMode"`
	}
	json.Unmarshal(raw, &res)
	return res.Collaboration.Mode
}

// collaborationForTurn retains the session settings. The nested settings
// take precedence over turn/start's standalone model and effort.
func (s *session) collaborationForTurn(mode string, params map[string]any) collaborationMode {
	model, _ := params["model"].(string)
	effort, _ := params["effort"].(string)
	settings := collaborationSettings{Model: firstNonEmpty(model, s.effective.Model, s.current.model)}
	if effort = firstNonEmpty(effort, s.effective.Effort); effort != "" {
		settings.Effort = &effort
	}
	return collaborationMode{Mode: mode, Settings: settings}
}
