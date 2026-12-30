package acp

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
)

// working is a session with a turn that runs.
func working(t *testing.T) (agent.Session, *wire) {
	t.Helper()
	s, w := connected(t)
	w.answer(send(t, s, w, "one"), `{"messageId":"u1"}`)
	w.state("running")
	want(t, s, "delivered one")
	return s, w
}

func TestV2Messages(t *testing.T) {
	s, w := working(t)
	w.update(`{"sessionUpdate":"agent_thought_chunk","messageId":"x","content":{"type":"text","text":"hm"}}`)
	w.say("x", "a")
	w.say("y", "b") // another message does not end the first
	w.say("x", "c")
	w.update(`{"sessionUpdate":"agent_message","messageId":"x"}`) // changes nothing
	w.update(`{"sessionUpdate":"agent_message","messageId":"x","content":[{"type":"text","text":"new"},{"type":"image"},{"type":"text","text":" text"}]}`)
	w.update(`{"sessionUpdate":"agent_message","messageId":"y","content":null}`)
	w.update(`{"sessionUpdate":"plan_update","plan":{"type":"markdown","planId":"p","content":"# Plan"}}`)
	w.update(`{"sessionUpdate":"plan_update","plan":{"type":"items","planId":"q","entries":[{"content":"step","priority":"high","status":"in_progress"}]}}`)
	want(t, s, "thought t:x hm", "reply m:x a", "reply m:y b", "reply m:x c", "reply m:x = new text", "reply m:y = ", "reply plan:p # Plan")
	if p, ok := event(t, s).(agent.PlanUpdated); !ok || p.PlanID != "q" || len(p.Items) != 1 || p.Items[0] != (agent.PlanItem{Text: "step", Status: agent.PlanInProgress}) {
		t.Errorf("plan = %+v", p)
	}
	w.update(`{"sessionUpdate":"compaction_update","compactionId":"c","status":"in_progress"}`)
	w.update(`{"sessionUpdate":"compaction_update","compactionId":"c","status":"completed"}`)
	w.update(`{"sessionUpdate":"compaction_update","compactionId":"c","status":"completed"}`)
	w.update(`{"sessionUpdate":"usage_update","used":10,"size":null}`)
	w.line(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"child","update":{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn"}}}`)
	want(t, s, "agent.Compacted", "agent.ContextUsage")
	quiet(t, s)
}

func TestV2Tools(t *testing.T) {
	s, w := working(t)
	w.update(`{"sessionUpdate":"tool_call_update","toolCallId":"c1","title":"Read","kind":"read","status":"pending","rawInput":{"path":"x"}}`)
	w.update(`{"sessionUpdate":"tool_call_content_chunk","toolCallId":"c1","content":{"type":"content","content":{"type":"text","text":"one"}}}`)
	w.update(`{"sessionUpdate":"tool_call_content_chunk","toolCallId":"c1","content":{"type":"content","content":{"type":"text","text":" two"}}}`)
	w.update(`{"sessionUpdate":"tool_call_update","toolCallId":"c1","title":"Read x","status":"paused"}`)
	w.update(`{"sessionUpdate":"tool_call_update","toolCallId":"c1","status":"completed"}`)
	w.update(`{"sessionUpdate":"tool_call_update","toolCallId":"c1","status":"in_progress"}`) // it ended
	want(t, s, "tool c1 Read", "output c1 one", "output c1 + two", "tool c1 Read x", "finished c1 one two")

	// A terminal's bytes split a character, and an escape sequence.
	chunk := func(data string) {
		w.update(fmt.Sprintf(`{"sessionUpdate":"terminal_output_chunk","terminalId":"t1","data":%q}`, base64.StdEncoding.EncodeToString([]byte(data))))
	}
	w.update(`{"sessionUpdate":"terminal_update","terminalId":"t1","command":"go test","cwd":"/w"}`)
	w.update(`{"sessionUpdate":"tool_call_update","toolCallId":"c2","title":"go test","kind":"execute","status":"in_progress","content":[{"type":"terminal","terminalId":"t1"}]}`)
	chunk("ok \xe4\xbd")
	chunk("\xa0\x1b[3")
	chunk("1mred\r\n")
	w.update(`{"sessionUpdate":"terminal_update","terminalId":"t1","exitStatus":{"exitCode":2}}`)
	w.update(`{"sessionUpdate":"tool_call_update","toolCallId":"c2","status":"failed"}`)
	want(t, s, "tool c2 go test", "output c2 ", "output c2 +ok ", "output c2 +你", "output c2 +red\n", "finished c2 ok 你red\n error exit 2")

	// One goes on in the background, past the turn.
	w.update(`{"sessionUpdate":"tool_call_update","toolCallId":"c3","title":"serve","status":"in_progress"}`)
	w.idle("end_turn")
	want(t, s, "tool c3 serve", "ended completed")
	w.update(`{"sessionUpdate":"tool_call_update","toolCallId":"c3","status":"cancelled","rawOutput":"bye"}`)
	f, ok := event(t, s).(agent.ToolFinished)
	if !ok || f.NativeThread != "s1" || f.Output != "bye" || !f.IsError {
		t.Errorf("finished = %+v", f)
	}
}

func TestV2Diffs(t *testing.T) {
	const patch = "diff --git /r/a b.txt /r/a b.txt\n--- /r/a b.txt\t\n+++ /r/a b.txt\t\n@@ -1,2 +1,2 @@\n x\n--- old\n+++ new\n" +
		"diff --git \"/r/\\344\\275\\240\" \"/r/\\344\\275\\240\"\nnew file mode 100644\n--- /dev/null\n+++ \"/r/\\344\\275\\240\"\n@@ -0,0 +1 @@\n+hi\n\\ No newline at end of file\n" +
		"diff --git /r/gone /r/gone\ndeleted file mode 100644\n--- /r/gone\n+++ /dev/null\n@@ -1 +0,0 @@\n-bye\n" +
		"diff --git /r/from /r/to\nsimilarity index 100%\nrename from /r/from\nrename to /r/to\n"
	got := diffChanges([]diffChange{{"modify", "/r/a b.txt", ""}, {"add", "/r/你", ""}, {"delete", "/r/gone", ""}, {"move", "/r/to", "/r/from"}, {"modify", "/r/logo.png", ""}}, patch)
	want := []agent.FileChange{
		{Path: "/r/a b.txt", Kind: agent.FileModified, Patch: "--- a//r/a b.txt\n+++ b//r/a b.txt\n@@ -1,2 +1,2 @@\n x\n--- old\n+++ new\n"},
		{Path: "/r/你", Kind: agent.FileAdded, Patch: "--- /dev/null\n+++ b//r/你\n@@ -0,0 +1 @@\n+hi\n\\ No newline at end of file\n"},
		{Path: "/r/gone", Kind: agent.FileDeleted, Patch: "--- a//r/gone\n+++ /dev/null\n@@ -1 +0,0 @@\n-bye\n"},
		{Path: "/r/from", Kind: agent.FileMoved, MovedTo: "/r/to"},
		{Path: "/r/logo.png", Kind: agent.FileModified},
	}
	if len(got) != len(want) {
		t.Fatalf("changes = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("change %d\n got %+v\nwant %+v", i, got[i], want[i])
		}
	}
}

func outcome(t *testing.T, m envelope) string {
	t.Helper()
	var r struct {
		Outcome struct{ Outcome, OptionID string }
	}
	if err := json.Unmarshal(m.Result, &r); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(r.Outcome.Outcome + " " + r.Outcome.OptionID)
}

func TestV2Permissions(t *testing.T) {
	s, w := working(t)
	const options = `"options":[{"optionId":"y","name":"Yes","kind":"allow_once"},{"optionId":"n","name":"No","kind":"reject_once"}]`
	ask := func(id, session, subject string) {
		w.line(`{"jsonrpc":"2.0","id":%s,"method":"session/request_permission","params":{"sessionId":%q,"title":"May I?","description":"For the test.","subject":%s,%s}}`, id, session, subject, options)
	}
	// The call comes with the request; IDs can be strings.
	ask(`"p-1"`, "s1", `{"type":"tool_call","toolCall":{"toolCallId":"c1","title":"Write","kind":"edit","locations":[{"path":"/r/x"}]}}`)
	want(t, s, "tool c1 Write")
	a, ok := event(t, s).(agent.ApprovalRequested)
	if !ok || a.ToolID != "c1" || a.Action != agent.ActionEdit || len(a.Paths) != 1 || a.Reason != "May I?\nFor the test." || len(a.Options) != 2 {
		t.Fatalf("asked %+v", a)
	}
	if err := s.RespondApproval(t.Context(), a.ID, "n", ""); err != nil {
		t.Fatal(err)
	}
	if m := w.expect(""); string(m.ID) != `"p-1"` || outcome(t, m) != "selected n" {
		t.Errorf("answered %s %s", m.ID, m.Result)
	}
	w.update(`{"sessionUpdate":"tool_call_update","toolCallId":"c1","status":"failed"}`)
	want(t, s, "finished c1  error declined")

	ask(`7`, "s1", `{"type":"command","command":"rm x","cwd":"/r"}`)
	if a, ok = event(t, s).(agent.ApprovalRequested); !ok || a.Action != agent.ActionCommand || a.Command != "rm x" || a.Cwd != "/r" {
		t.Fatalf("asked %+v", a)
	}
	// The Agent takes it back; twice does nothing more.
	w.line(`{"jsonrpc":"2.0","method":"$/cancel_request","params":{"requestId":7}}`)
	w.line(`{"jsonrpc":"2.0","method":"$/cancel_request","params":{"requestId":7}}`)
	want(t, s, "expired "+a.ID)
	if m := w.expect(""); outcome(t, m) != "cancelled" {
		t.Errorf("answered %s", m.Result)
	}

	// A session it started asks too; one not known is refused.
	ask(`8`, "child", `{"type":"command","command":"ls","cwd":"/r"}`)
	if m := w.expect(""); m.Error == nil {
		t.Errorf("an unknown session was answered %s", m.Result)
	}
	w.update(`{"sessionUpdate":"subagent_update","sessionId":"child"}`)
	ask(`9`, "child", `{"type":"_new"}`)
	if a, ok = event(t, s).(agent.ApprovalRequested); !ok || a.Action != agent.ActionTool || a.Tool != "May I?" {
		t.Fatalf("asked %+v", a)
	}
	// A stop lets go of what waits.
	if err := s.Interrupt(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.expect("session/cancel")
	if m := w.expect(""); outcome(t, m) != "cancelled" {
		t.Errorf("answered %s", m.Result)
	}
	w.idle("cancelled")
	want(t, s, "ended canceled interrupted")

	w.line(`{"jsonrpc":"2.0","id":10,"method":"fs/read_text_file","params":{}}`)
	if m := w.expect(""); m.Error == nil || m.Error.Code != codeNoMethod {
		t.Errorf("an unknown request was answered %s", m.Result)
	}
}

// Between turns, for what works in the background, a form is asked too.
func TestV2Elicitation(t *testing.T) {
	s, w := connected(t)
	w.line(`{"jsonrpc":"2.0","id":"f","method":"elicitation/create","params":{"mode":"form","sessionId":"s1","message":"Name?",
		"requestedSchema":{"type":"object","properties":{"name":{"type":"string","title":"Name"}},"required":["name"]}}}`)
	a, ok := event(t, s).(agent.ApprovalRequested)
	if !ok || a.Action != agent.ActionQuestion || len(a.Questions) != 1 {
		t.Fatalf("asked %+v", a)
	}
	if err := s.(agent.QuestionAnswerer).RespondQuestion(t.Context(), a.ID, map[string][]string{"name": {"x"}}); err != nil {
		t.Fatal(err)
	}
	if m := w.expect(""); string(m.ID) != `"f"` || !strings.Contains(string(m.Result), `"accept"`) || !strings.Contains(string(m.Result), `"name":"x"`) {
		t.Errorf("answered %s", m.Result)
	}
}

func TestTerminalText(t *testing.T) {
	term := &terminal{}
	var got string
	for _, part := range []string{"10%\r", "20%\r\n", "\x1b]0;title\x07a\x1b]8;;x\x1b", "\\b\x1b(B\x00c", "\xff\xe4", "\xbd\xa0"} {
		got += term.write([]byte(part))
	}
	if got != "10%\n20%\nabc\uFFFD你" || term.told() != got {
		t.Errorf("text = %q", got)
	}
	big := &terminal{}
	big.write([]byte(strings.Repeat("x", maxTerminal+10)))
	if more := big.write([]byte("y")); more != "" || len(big.told()) != maxTerminal {
		t.Errorf("kept %d", len(big.told()))
	}
}
