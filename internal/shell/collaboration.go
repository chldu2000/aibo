package shell

import (
	"context"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

type collaborationModes struct {
	list    []agent.CollaborationMode
	loading bool
	version int
}

func (s *Shell) collaborationModesOf(kind agent.Kind) []agent.CollaborationMode {
	if s.collaborationModes == nil {
		s.collaborationModes = map[agent.Kind]*collaborationModes{}
	}
	version := s.wb.ListsVersion(kind)
	old := s.collaborationModes[kind]
	if old != nil && (old.loading || old.version == version) {
		return old.list
	}
	entry := &collaborationModes{loading: true, version: version}
	if old != nil {
		entry.list = old.list
	}
	s.collaborationModes[kind] = entry
	go func() {
		list, err := s.wb.CollaborationModes(context.Background(), kind)
		s.later(func() {
			entry.loading = false
			if err == nil {
				entry.list = list
			}
		})
	}()
	return entry.list
}

func (s *Shell) collaborationControl(c *ui.Context, x model.Session, running bool) {
	list := s.collaborationModesOf(x.Agent)
	if len(list) == 0 {
		return
	}
	id := x.CollaborationMode
	if id == "" {
		id = s.wb.Status(x.ID).CollaborationMode
	}
	current := agent.CollaborationMode{ID: id, Name: id}
	for _, m := range list {
		if m.ID == id || id == "" && m.Default {
			current = m
			break
		}
	}
	if current.Name == "" {
		current.Name = locales.CollaborationModes()
	}
	t := c.Theme()
	tip := locales.CollaborationModeTip()
	if running {
		tip = locales.CollaborationModeBusy()
	}
	button := ui.Row(c).Gap(4).Padding(4, 8).Radius(8).AlignItems(ui.Center).
		Label(locales.CollaborationModeLabel(current.Name)).Tooltip(tip).Children(func() {
		icon(c, "list.bullet").Size(13).Color(t.TextMuted)
		ui.Text(c, current.Name).FontSize(12).TextColor(t.TextMuted)
	})
	open := !running && s.collaborationMenu == x.ID
	if !running {
		if button.Hovered() {
			button.Background(t.SurfaceHover)
		}
		if button.Clicked() {
			open = !open
		}
	}
	ui.Popover(c, button, &open, func() {
		ui.Column(c).Width(220).Gap(8).Padding(14).Children(func() {
			ui.Text(c, locales.CollaborationModes()).Bold().TextColor(t.Text)
			for _, m := range list {
				row := pickRow(c, m.ID, locales.CollaborationModeChoice(m.Name), func() {
					symbol := "circle"
					if m.ID == current.ID {
						symbol = "checkmark.circle.fill"
					}
					icon(c, symbol).Size(14).Color(t.Accent)
					ui.Text(c, m.Name).TextColor(t.Text)
				})
				if row.Clicked() {
					if m.ID != current.ID {
						if err := s.wb.SetCollaborationMode(x.ID, m.ID); err != nil {
							s.notice = s.failed(locales.CollaborationModeFailed, err)
						}
					}
					open = false
				}
			}
		})
	})
	s.collaborationMenu = ""
	if open {
		s.collaborationMenu = x.ID
	}
}
