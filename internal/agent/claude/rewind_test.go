package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

// The answers here follow the Agent SDK's RewindFilesResult;
// TestContractRewindFiles records the real ones.

type rewindResult struct {
	agent.FileRewind
	err error
}

// answering calls do, answers what it asks with response, and returns what
// it asked.
func (w *wire) answering(t *testing.T, response string, do func(context.Context, string) (agent.FileRewind, error)) (map[string]any, rewindResult) {
	t.Helper()
	ch := make(chan rewindResult, 1)
	go func() {
		r, err := do(t.Context(), "u1")
		ch <- rewindResult{r, err}
	}()
	var sent struct {
		RequestID string         `json:"request_id"`
		Request   map[string]any `json:"request"`
	}
	for deadline := time.Now().Add(5 * time.Second); sent.RequestID == ""; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("asked nothing")
		}
		w.mu.Lock()
		if w.out.Len() > 0 {
			json.Unmarshal(w.out.Bytes(), &sent)
			w.out.Reset()
		}
		w.mu.Unlock()
	}
	w.mu.Lock()
	evs := w.receive([]byte(fmt.Sprintf(`{"type":"control_response","response":{"request_id":%q,%s}}`, sent.RequestID, response)))
	w.mu.Unlock()
	if len(evs) != 0 {
		t.Errorf("events %#v", evs)
	}
	return sent.Request, <-ch
}

func TestRewindFiles(t *testing.T) {
	w := newWire()
	for _, dry := range []bool{true, false} {
		do := w.RewindFiles
		if dry {
			do = w.PreviewFiles
		}
		req, r := w.answering(t, `"subtype":"success","response":{"canRewind":true,"filesChanged":["a","b"],"insertions":3,"deletions":4,"skippedLinks":1}`, do)
		if want := (agent.FileRewind{Files: []string{"a", "b"}, Insertions: 3, Deletions: 4, Skipped: 1}); r.err != nil || !reflect.DeepEqual(r.FileRewind, want) {
			t.Errorf("%+v", r)
		}
		if req["subtype"] != "rewind_files" || req["user_message_id"] != "u1" || req["dry_run"] != dry {
			t.Errorf("asked %v", req)
		}
	}
	for i, response := range []string{
		`"subtype":"success","response":{"canRewind":false,"error":"No file checkpoint found for this message."}`,
		`"subtype":"error","error":"rewind_files_failed"`,
		`"subtype":"success","response":{}`,
		`"subtype":"success"`,
	} {
		undelivered := i == 0
		_, r := w.answering(t, response, w.RewindFiles)
		if r.err == nil || agent.IsUndelivered(r.err) != undelivered || errors.Is(r.err, agent.ErrNoCheckpoint) != undelivered {
			t.Errorf("%s: %v", response, r.err)
		}
	}
}

// Without an answer, whether the files were restored is not known.
func TestRewindWithoutAnAnswer(t *testing.T) {
	w := newWire()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := w.RewindFiles(ctx, "u1"); err == nil || agent.IsUndelivered(err) {
		t.Errorf("given up: %v", err)
	}
	w.exited = make(chan struct{})
	close(w.exited)
	if _, err := w.RewindFiles(t.Context(), "u1"); !errors.Is(err, agent.ErrClosed) || agent.IsUndelivered(err) {
		t.Errorf("exited: %v", err)
	}
	if n := len(w.parser.answers); n != 0 {
		t.Errorf("still waits for %d answers", n)
	}
	w.out.Reset()
	w.running = true
	if _, err := w.RewindFiles(t.Context(), "u1"); !errors.Is(err, agent.ErrBusy) {
		t.Errorf("while a turn runs: %v", err)
	}
	w.running, w.readOnly = false, true
	if _, err := w.RewindFiles(t.Context(), "u1"); !errors.Is(err, errReadOnly) {
		t.Errorf("read-only: %v", err)
	}
	if w.out.Len() != 0 {
		t.Errorf("wrote %s", w.out.String())
	}
}

// Where Claude Code keeps the files, a message's uuid names its checkpoint.
func TestCheckpointIsTheMessage(t *testing.T) {
	w := newWire()
	w.parser.checkpoints = true
	if err := w.Send(t.Context(), agent.Turn{ID: "t_1", Text: "one"}); err != nil {
		t.Fatal(err)
	}
	first := w.wrote(t)[0].UUID
	w.gets(t, echo(first), agent.Delivered{TurnID: "t_1", By: agent.ByEcho, Checkpoint: first})
	if err := w.Steer(t.Context(), agent.Turn{ID: "t_2", Text: "two"}); err != nil {
		t.Fatal(err)
	}
	second := w.wrote(t)[0].UUID
	w.gets(t, completed, done)
	w.gets(t, echo(second), agent.TurnStarted{InputID: "t_2", By: agent.ByEcho, Checkpoint: second})
}

// Only a session that can change files has them kept.
func TestCheckpointEnvironment(t *testing.T) {
	off := strings.Replace(checkpointEnv, "true", "false", 1)
	env := environ([]string{off}, agent.StartOptions{})
	if i := slices.Index(env, checkpointEnv); i < slices.Index(env, off) {
		t.Error("not enabled")
	}
	if slices.Contains(environ(nil, agent.StartOptions{ReadOnly: true}), checkpointEnv) {
		t.Error("enabled for a read-only session")
	}
}
