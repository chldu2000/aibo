package store_test

import (
	"errors"
	"testing"

	"github.com/chldu2000/aibo/internal/model"
	"github.com/chldu2000/aibo/internal/store"
)

func TestFinishBackgroundToolOnce(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.AddWorkspace(model.Workspace{ID: "w", Path: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(model.Session{ID: "s", WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	m := model.Message{Kind: model.ToolCall, State: model.Interrupted,
		Tool: &model.Tool{NativeThread: "thread", NativeItem: "cmd", Output: "partial"}}
	m.Seq, err = st.AppendMessage("s", m)
	if err != nil {
		t.Fatal(err)
	}
	m.State, m.Tool.Done, m.Tool.Output = model.Done, true, "final"
	if err := st.UpdateMessage("s", m); !errors.Is(err, store.ErrMessageEnded) {
		t.Fatalf("ordinary update: %v", err)
	}
	reject := func(candidate model.Message) {
		t.Helper()
		if err := st.FinishBackgroundTool("s", candidate); !errors.Is(err, store.ErrMessageEnded) {
			t.Fatalf("unexpected write result: %v", err)
		}
	}
	wrong := m.Clone()
	wrong.Tool.NativeThread = "other"
	reject(wrong)
	wrong = m.Clone()
	wrong.Tool.NativeItem = "other"
	reject(wrong)
	wrong = m.Clone()
	wrong.Tool.Done = false
	reject(wrong)
	if err := st.FinishBackgroundTool("s", m); err != nil {
		t.Fatal(err)
	}
	m.Tool.Output = "duplicate"
	reject(m)
	msgs, err := st.Messages("s")
	if err != nil || len(msgs) != 1 || msgs[0].Tool.Output != "final" {
		t.Fatalf("result overwritten: %v %v", msgs, err)
	}
}
