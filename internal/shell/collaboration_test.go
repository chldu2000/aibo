package shell_test

import (
	"context"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/shell"
	"github.com/chldu2000/aibo/internal/workbench"
	"github.com/chldu2000/aibo/locales"
	"github.com/egoist/mygo/ui"
)

type collaborationAgent struct{ *fake.Agent }

func (collaborationAgent) CollaborationModes(context.Context) ([]agent.CollaborationMode, error) {
	return []agent.CollaborationMode{{ID: "plan", Name: "Plan"}, {ID: "default", Name: "Default", Default: true}}, nil
}

func TestCollaborationToggle(t *testing.T) {
	for _, offersModes := range []bool{false, true} {
		name := "without capability"
		if offersModes {
			name = "with capability"
		}
		t.Run(name, func(t *testing.T) {
			var a agent.Agent = fake.New(nil)
			if offersModes {
				a = collaborationAgent{a.(*fake.Agent)}
			}
			wb, err := workbench.Open(workbench.Options{DataDir: t.TempDir(), Agents: []agent.Agent{a}})
			if err != nil {
				t.Fatal(err)
			}
			defer wb.Close()
			ws, _ := wb.AddWorkspace(t.TempDir())
			s, _ := wb.NewSession(ws.ID, a.Kind(), "")
			sh := shell.New(wb, shell.Options{Only: s.ID})
			defer sh.Close()
			tt := ui.NewTester(sh.View, 1100, 850)
			waitForText := func(value string) {
				t.Helper()
				for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
					tt.Frame()
					tt.Advance(time.Second)
					if tt.HasText(value) {
						return
					}
					time.Sleep(time.Millisecond)
				}
				t.Fatalf("missing %q in %q", value, tt.Texts())
			}
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatalf("%v, window shows %q", err, tt.Texts())
				}
			}
			waitForText("Ask")
			if !offersModes {
				if tt.HasText("Default") || tt.HasText("Plan") {
					t.Fatalf("collaboration control appeared for an Agent without it: %q", tt.Texts())
				}
				return
			}
			waitForText("Default")
			click(locales.CollaborationModeLabel("Default"))
			click(locales.CollaborationModeChoice("Plan"))
			waitForText("Plan")
			click(locales.CollaborationModeLabel("Plan"))
			click(locales.CollaborationModeChoice("Default"))
			waitForText("Default")
			if !tt.HasText("Ask") {
				t.Fatal("the mode control disappeared")
			}
		})
	}
}
