package claude

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
)

// The lines Claude Code answers with here are written after its documented
// fields; steer_contract_test.go records the real ones.

const completed = `{"type":"result","subtype":"success","terminal_reason":"completed"}`

// wire is a session without a process, and what it wrote.
type wire struct {
	*session
	out bytes.Buffer
}

type pipe struct{ *bytes.Buffer }

func (pipe) Close() error { return nil }

func newWire() *wire {
	w := &wire{}
	w.session = &session{stdin: pipe{&w.out}, parser: newParser(), log: agent.Discard}
	return w
}

// line is a line written to Claude Code.
type line struct {
	Type, UUID, Priority string
	RequestID            string `json:"request_id"`
	Request              struct {
		Subtype     string
		MessageUUID string `json:"message_uuid"`
	}
}

// wrote returns the lines written since the last call.
func (w *wire) wrote(t *testing.T) []line {
	t.Helper()
	var out []line
	for _, b := range bytes.Split(bytes.TrimSpace(w.out.Bytes()), []byte("\n")) {
		if len(b) == 0 {
			continue
		}
		var l line
		if err := json.Unmarshal(b, &l); err != nil {
			t.Fatal(err)
		}
		out = append(out, l)
	}
	w.out.Reset()
	return out
}

// steered is a session whose turn t_1 runs, confirmed, with t_2 steered into
// it: its uuid.
func steered(t *testing.T) (*wire, string) {
	t.Helper()
	w := newWire()
	if err := w.Send(t.Context(), agent.Turn{ID: "t_1", Text: "one"}); err != nil {
		t.Fatal(err)
	}
	sent := w.wrote(t)
	if len(sent) != 1 || sent[0].UUID == "" || sent[0].Priority != "" {
		t.Fatalf("sent %+v", sent)
	}
	w.gets(t, echo(sent[0].UUID), agent.Delivered{TurnID: "t_1", By: agent.ByEcho})
	if err := w.Steer(t.Context(), agent.Turn{ID: "t_2", Text: "two"}); err != nil {
		t.Fatal(err)
	}
	sent = w.wrote(t)
	if len(sent) != 1 || sent[0].Type != "user" || sent[0].UUID == "" || sent[0].Priority != "next" {
		t.Fatalf("steered %+v", sent)
	}
	return w, sent[0].UUID
}

func echo(uuid string) string {
	return fmt.Sprintf(`{"type":"user","uuid":%q,"isReplay":true,"message":{"role":"user","content":"two"}}`, uuid)
}

// gets has the session receive a line, which must tell just want.
func (w *wire) gets(t *testing.T, line string, want ...agent.Event) {
	t.Helper()
	got := w.receive([]byte(line))
	if len(got) != len(want) {
		t.Fatalf("%s\n→ %#v\nwant %#v", line, got, want)
	}
	for i := range got {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Errorf("%s\n→ %#v\nwant %#v", line, got[i], want[i])
		}
	}
}

var done = agent.TurnEnded{Reason: agent.EndCompleted, Native: "completed"}

// Taken at a tool boundary, the message belongs to the turn, which its
// result ends.
func TestSteerJoinsTheTurn(t *testing.T) {
	w, id := steered(t)
	w.gets(t, echo(id), agent.Delivered{TurnID: "t_2", By: agent.ByEcho})
	w.gets(t, echo(id)) // once
	w.gets(t, completed, done)
	if w.running {
		t.Error("still running")
	}
	if err := w.Steer(t.Context(), agent.Turn{ID: "t_3", Text: "x"}); !errors.Is(err, agent.ErrNoTurnToSteer) || !agent.IsUndelivered(err) {
		t.Errorf("steering without a turn: %v", err)
	}
	if sent := w.wrote(t); len(sent) != 0 {
		t.Errorf("wrote %+v", sent)
	}
}

// Taken only after the result, it begins a turn of its own. Until then
// nothing else can be sent, nor steered.
func TestSteerBeginsTheNextTurn(t *testing.T) {
	w, id := steered(t)
	w.gets(t, completed, done)
	if err := w.Send(t.Context(), agent.Turn{Text: "x"}); !errors.Is(err, agent.ErrBusy) {
		t.Errorf("send between the turns: %v", err)
	}
	if err := w.Steer(t.Context(), agent.Turn{Text: "x"}); !errors.Is(err, agent.ErrNoTurnToSteer) {
		t.Errorf("steer between the turns: %v", err)
	}
	w.gets(t, echo("00000000-0000-4000-8000-000000000000"))
	w.gets(t, echo(id), agent.TurnStarted{InputID: "t_2", By: agent.ByEcho})
	if !w.running {
		t.Error("the next turn does not run")
	}
	w.gets(t, completed, done)
	if w.running {
		t.Error("still running")
	}
}

// Several left over begin one turn together.
func TestSteeredTogether(t *testing.T) {
	w, id := steered(t)
	w.Steer(t.Context(), agent.Turn{ID: "t_3", Text: "three"})
	other := w.wrote(t)[0].UUID
	w.gets(t, completed, done)
	w.gets(t, echo(id), agent.TurnStarted{InputID: "t_2", By: agent.ByEcho})
	w.gets(t, echo(other), agent.Delivered{TurnID: "t_3", By: agent.ByEcho})
	w.gets(t, completed, done)
	if w.running {
		t.Error("still running")
	}
}

// Stopping takes back what waits, before the interrupt.
func TestStopTakesSteeredBack(t *testing.T) {
	w, id := steered(t)
	w.Interrupt(t.Context())
	sent := w.wrote(t)
	if len(sent) != 2 || sent[0].Request.Subtype != "cancel_async_message" || sent[0].Request.MessageUUID != id || sent[1].Request.Subtype != "interrupt" {
		t.Fatalf("wrote %+v", sent)
	}
	w.gets(t, fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"cancelled":true}}}`, sent[0].RequestID),
		agent.SteerFailed{InputID: "t_2", Err: agent.Undelivered(agent.ErrNoTurnToSteer)})
	w.gets(t, `{"type":"result","subtype":"error_during_execution","terminal_reason":"aborted_tools"}`,
		agent.TurnEnded{Interrupted: true, Reason: agent.EndCanceled, Native: "aborted_tools"})
	if w.running || w.stopNext {
		t.Error("still running")
	}
}

// What could not be taken back begins a turn after the stop, which is
// stopped as well.
func TestStopReachesTheNextTurn(t *testing.T) {
	w, id := steered(t)
	w.Interrupt(t.Context())
	req := w.wrote(t)[0].RequestID
	w.gets(t, fmt.Sprintf(`{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":"unsupported"}}`, req))
	w.gets(t, `{"type":"result","terminal_reason":"aborted_tools"}`, agent.TurnEnded{Interrupted: true, Reason: agent.EndCanceled, Native: "aborted_tools"})
	w.gets(t, echo(id), agent.TurnStarted{InputID: "t_2", By: agent.ByEcho})
	if sent := w.wrote(t); len(sent) != 1 || sent[0].Request.Subtype != "interrupt" {
		t.Errorf("wrote %+v", sent)
	}
}

// Stopped between the turns, only the message is taken back.
func TestStopBetweenTurns(t *testing.T) {
	w, _ := steered(t)
	w.gets(t, completed, done)
	w.Interrupt(t.Context())
	sent := w.wrote(t)
	if len(sent) != 1 || sent[0].Request.Subtype != "cancel_async_message" {
		t.Fatalf("wrote %+v", sent)
	}
	w.gets(t, fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"cancelled":true}}}`, sent[0].RequestID),
		agent.SteerFailed{InputID: "t_2", Err: agent.Undelivered(agent.ErrNoTurnToSteer)})
	if w.running {
		t.Error("still running")
	}
}

// A second result without the echo: nothing will tell.
func TestSteerWithoutEcho(t *testing.T) {
	w, _ := steered(t)
	w.gets(t, completed, done)
	w.gets(t, completed, done, agent.SteerFailed{InputID: "t_2", Err: errNoEcho})
	if w.running || agent.IsUndelivered(errNoEcho) {
		t.Error("still running, or known not to have arrived")
	}
}

// Echoes that are no message of aibo's say nothing: this one is Claude
// Code's, recorded after "/model" (.scratch/aibo-v1-followups/research/06-probes).
func TestOtherEchoes(t *testing.T) {
	w, _ := steered(t)
	w.gets(t, "{\"type\": \"user\", \"message\": {\"role\": \"user\", \"content\": \"<local-command-stdout>Set model to `sonnet (claude-sonnet-5-5)`</local-command-stdout>\"}, \"parent_tool_use_id\": null, \"uuid\": \"f98fd94a-cec6-4eb1-a922-ed7b38aa1346\", \"isReplay\": true}")
}

func TestInputSupport(t *testing.T) {
	in := newWire().InputSupport()
	if !in[agent.InputText].Steer || !in[agent.InputFile].Steer || in[agent.InputImage].Steer || in[agent.InputCommand] != (agent.InputSupport{}) {
		t.Errorf("declared %+v", in)
	}
	if !slices.Contains(New("claude").args(agent.StartOptions{}), "--replay-user-messages") {
		t.Error("the echoes are not asked for")
	}
}
