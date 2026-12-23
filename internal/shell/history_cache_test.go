package shell

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/agent/fake"
	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/workbench"
)

func TestHistoryHiddenWindowAndDraft(t *testing.T) {
	var minutes atomic.Int64
	w, err := workbench.Open(workbench.Options{
		DataDir: t.TempDir(), Agents: []agent.Agent{fake.New(fake.Demo)},
		Now: func() time.Time { return time.Unix(1000+60*minutes.Load(), 0) },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	ws, err := w.AddWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for range 8 {
		x, err := w.NewSession(ws.ID, fake.Kind, "")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, x.ID)
	}
	main := New(w, Options{})
	defer main.Close()
	id := ids[0]
	main.Open(id)
	v := main.view(id)
	v.draft, v.attachments = "unsent", []model.Attachment{{File: "draft.png"}}
	v.list.FollowEnd = false
	v.frame.text = "cached reply"
	other := New(w, Options{Only: id})
	other.SetVisible(false)
	main.Open(ids[1])
	minutes.Add(6)
	for _, next := range ids[2:] {
		main.Open(next)
	}
	main.apply()
	if !v.loaded {
		t.Fatal("hidden window lost its selection")
	}
	other.Close()
	for _, next := range ids[1:] {
		main.Open(next)
		main.view(next)
	}
	main.apply()
	if !v.loaded {
		t.Fatal("grace did not start when last window left")
	}
	minutes.Add(5)
	main.Open(ids[1])
	main.apply()
	if v.loaded || v.msgs != nil || v.frame.text != "" {
		t.Fatal("retained message cache")
	}
	main.Open(id)
	if got := main.view(id); !got.loaded || got.draft != "unsent" || len(got.attachments) != 1 ||
		got.attachments[0].File != "draft.png" || got.list.FollowEnd {
		t.Fatal("lost composer or list state")
	}
}
