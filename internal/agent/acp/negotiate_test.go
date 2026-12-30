package acp

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/chldu2000/aibo/internal/agent"
)

// requestOf reads the parameters of an initialize.
func requestOf(t *testing.T, m envelope) map[string]json.RawMessage {
	t.Helper()
	var p map[string]json.RawMessage
	if err := json.Unmarshal(m.Params, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// Agents of every kind against every policy: which handshakes come, in which
// version's words, how many processes, and what is made of the outcome. No
// session is begun before the last handshake.
func TestNegotiation(t *testing.T) {
	const unsupported = `{"code":-32022,"message":"unsupported version","data":{"requested":%s,"supported":[3]}}`
	// Each agent answers an initialize of the version asked.
	v1Only := func(string) string { return `"result":` + hello1 }
	v2Only := func(string) string { return `"result":` + hello2 }
	dual := func(v string) string {
		if v == "2" {
			return `"result":` + hello2
		}
		return `"result":` + hello1
	}
	strict := func(v string) string { // supports only v3, and says so
		return `"error":` + strings.Replace(unsupported, "%s", v, 1)
	}
	for _, tc := range []struct {
		name   string
		agent  func(string) string
		policy Policy
		asked  []string
		got    int // the version agreed; 0 when none is
		peer   []int
	}{
		{"v1-only", v1Only, "", []string{"1"}, 1, nil},
		{"v1-only", v1Only, PolicyV1, []string{"1"}, 1, nil},
		{"v1-only", v1Only, PolicyV2, []string{"2"}, 0, []int{1}},
		{"v1-only", v1Only, PolicyAuto, []string{"2", "1"}, 1, nil},
		{"v2-only", v2Only, PolicyV1, []string{"1"}, 0, []int{2}},
		{"v2-only", v2Only, PolicyV2, []string{"2"}, 2, nil},
		{"v2-only", v2Only, PolicyAuto, []string{"2"}, 2, nil},
		{"dual", dual, PolicyV1, []string{"1"}, 1, nil},
		{"dual", dual, PolicyV2, []string{"2"}, 2, nil},
		{"dual", dual, PolicyAuto, []string{"2"}, 2, nil},
		{"v3-only", strict, PolicyV1, []string{"1"}, 0, []int{3}},
		{"v3-only", strict, PolicyV2, []string{"2"}, 0, []int{3}},
		{"v3-only", strict, PolicyAuto, []string{"2"}, 0, []int{3}},
	} {
		t.Run(tc.name+" "+string(tc.policy), func(t *testing.T) {
			t.Parallel()
			p := newPeers(t, tc.policy)
			p.agent.SetClientMeta(map[string]any{"parameterizedModelPicker": true})
			ch := p.start(agent.StartOptions{})
			var w *wire
			for i, version := range tc.asked {
				if w != nil {
					w.closed() // the one before is over, and began nothing
				}
				w = p.accept()
				m := w.expect("initialize")
				req := requestOf(t, m)
				if string(req["protocolVersion"]) != version {
					t.Fatalf("handshake %d asked for %s, want %s", i, req["protocolVersion"], version)
				}
				names := []string{"capabilities", "info"}
				if version == "1" {
					names = []string{"clientCapabilities", "clientInfo"}
				}
				if len(req) != 3 || req[names[0]] == nil || req[names[1]] == nil {
					t.Errorf("v%s handshake has %s", version, m.Params)
				}
				if !strings.Contains(string(req[names[0]]), `"_meta":{"parameterizedModelPicker":true}`) {
					t.Errorf("v%s handshake lost the extension: %s", version, m.Params)
				}
				w.line(`{"jsonrpc":"2.0","id":%s,%s}`, m.ID, tc.agent(version))
			}
			if tc.got == 0 {
				_, err := p.result(ch)
				var v *agent.VersionError
				if !errors.As(err, &v) || !errors.Is(err, agent.ErrStartFailed) || !slices.Equal(v.Peer, tc.peer) {
					t.Fatalf("Start = %v", err)
				}
				w.closed()
				p.none()
				if _, ok := p.agent.Negotiated(); ok {
					t.Error("a version counts as agreed")
				}
				return
			}
			result := new2
			if tc.got == 1 {
				result = `{"sessionId":"s1"}`
			}
			w.answer(w.expect("session/new"), result)
			s, err := p.result(ch)
			if err != nil {
				t.Fatal(err)
			}
			if n, ok := p.agent.Negotiated(); !ok || n != (Negotiated{Version: tc.got}) {
				t.Errorf("Negotiated = %+v", n)
			}
			support := s.(agent.InputDeclarer).InputSupport()
			if got := support[agent.InputText].WhileRunning; got != (tc.got == 2) {
				t.Errorf("takes messages while running: %v", got)
			}
			p.none()
		})
	}
}

// What an auto handshake in v2 fails with, and whether it is tried in v1.
func TestFallback(t *testing.T) {
	for _, tc := range []struct {
		name, answer string
		falls        bool
		is           error
	}{
		{"names a v1 field", `{"code":-32602,"message":"Invalid params","data":"missing field clientCapabilities"}`, true, nil},
		{"unexplained", `{"code":-32602,"message":"Invalid params"}`, false, nil},
		{"signed out", `{"code":-32000,"message":"Authentication required"}`, false, agent.ErrNotLoggedIn},
		{"internal", `{"code":-32603,"message":"clientInfo broke"}`, false, nil},
		{"both", `{"code":-32022,"message":"no","data":{"supported":[1]}}`, false, nil},
		{"hangs up", "", false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := newPeers(t, PolicyAuto)
			ch := p.start(agent.StartOptions{})
			w := p.accept()
			m := w.expect("initialize")
			if tc.answer == "" {
				w.conn.Close()
			} else {
				w.line(`{"jsonrpc":"2.0","id":%s,"error":%s}`, m.ID, tc.answer)
			}
			if tc.falls {
				w.closed()
				w = p.accept()
				w.answer(w.expect("initialize"), hello1)
				w.answer(w.expect("session/new"), `{"sessionId":"s1"}`)
				if _, err := p.result(ch); err != nil {
					t.Fatal(err)
				}
				p.none()
				return
			}
			_, err := p.result(ch)
			if !errors.Is(err, agent.ErrStartFailed) || tc.is != nil && !errors.Is(err, tc.is) {
				t.Errorf("Start = %v", err)
			}
			p.none()
		})
	}
}

// A fallback that fails says what came of both handshakes, and is the last.
func TestFallbackFails(t *testing.T) {
	p := newPeers(t, PolicyAuto)
	ch := p.start(agent.StartOptions{})
	w := p.accept()
	w.answer(w.expect("initialize"), hello1)
	w = p.accept()
	w.fail(w.expect("initialize"), -32603, "cannot read its settings")
	_, err := p.result(ch)
	if err == nil || !strings.Contains(err.Error(), "cannot read its settings") || !strings.Contains(err.Error(), "requested 2, the Agent reported 1") {
		t.Errorf("Start = %v", err)
	}
	p.none()

	ch = p.start(agent.StartOptions{})
	w = p.accept()
	w.answer(w.expect("initialize"), hello1)
	w = p.accept()
	w.answer(w.expect("initialize"), hello2)
	_, err = p.result(ch)
	var v *agent.VersionError
	if !errors.As(err, &v) || v.Requested != 1 || !v.Speaks(2) || !strings.Contains(v.Before, "requested 2") {
		t.Errorf("Start = %v", err)
	}
	p.none()
}

// An Agent that keeps no sessions in v2, one that takes no MCP server, and
// one that takes no images.
func TestV2Missing(t *testing.T) {
	p := newPeers(t, PolicyV2)
	ch := p.start(agent.StartOptions{})
	w := p.accept()
	w.answer(w.expect("initialize"), `{"protocolVersion":2,"info":{"name":"p","version":"1"},"capabilities":{"session":null},"authMethods":[]}`)
	if _, err := p.result(ch); !errors.Is(err, errNoSessions) || !errors.Is(err, agent.ErrStartFailed) {
		t.Errorf("without sessions, Start = %v", err)
	}
	w.closed()

	const bare = `{"protocolVersion":2,"info":{"name":"p","version":"1"},"capabilities":{"session":{"prompt":{"image":null}}},"authMethods":[]}`
	ch = p.start(agent.StartOptions{MCP: &agent.MCPServer{URL: "http://127.0.0.1:1", Token: "x"}})
	w = p.accept()
	w.answer(w.expect("initialize"), bare)
	if _, err := p.result(ch); err == nil || !strings.Contains(err.Error(), "HTTP MCP") {
		t.Errorf("without MCP, Start = %v", err)
	}
	w.closed()

	ch = p.start(agent.StartOptions{})
	w = p.accept()
	w.answer(w.expect("initialize"), bare)
	w.answer(w.expect("session/new"), `{"sessionId":"s1"}`)
	s, err := p.result(ch)
	if err != nil {
		t.Fatal(err)
	}
	if s.(agent.ImageSupport).SupportsImages() || s.(agent.InputDeclarer).InputSupport()[agent.InputImage].Acknowledged {
		t.Error("images are offered")
	}
	err = s.Send(t.Context(), agent.Turn{Text: "x", Images: []agent.Image{{Path: "none.png", MIME: "image/png"}}})
	if !errors.Is(err, agent.ErrImagesUnsupported) || !agent.IsUndelivered(err) {
		t.Errorf("Send = %v", err)
	}
}

// The probe and the sessions shake hands each for itself: an Agent replaced
// in between answers one in v1 and the other in v2, and both sessions go on
// side by side. Changing the policy drops the lists.
func TestConnectionsNegotiateAlone(t *testing.T) {
	p := newPeers(t, PolicyAuto)
	type listed struct {
		models []agent.Model
		err    error
	}
	lists := make(chan listed, 1)
	ask := func() {
		models, err := p.agent.Models(t.Context())
		lists <- listed{models, err}
	}
	go ask()
	probe := p.accept()
	probe.answer(probe.expect("initialize"), hello1)
	probe = p.accept()
	probe.answer(probe.expect("initialize"), hello1)
	probe.answer(probe.expect("session/new"), `{"sessionId":"probe","configOptions":[{"id":"model","category":"model","type":"select","currentValue":"old","options":[{"value":"old","name":"Old"}]}]}`)
	probe.fail(probe.expect("cursor/list_available_models"), -32601, "no")
	probe.answer(probe.expect("session/delete"), `{}`)
	if r := <-lists; r.err != nil || len(r.models) != 1 || r.models[0].ID != "old" {
		t.Fatalf("Models = %+v", r)
	}
	if n, _ := p.agent.Negotiated(); n != (Negotiated{Version: 1, Probe: true}) {
		t.Errorf("Negotiated = %+v", n)
	}

	ch := p.start(agent.StartOptions{})
	old := p.accept()
	old.answer(old.expect("initialize"), hello1)
	old = p.accept()
	old.answer(old.expect("initialize"), hello1)
	old.answer(old.expect("session/new"), `{"sessionId":"s1"}`)
	first, err := p.result(ch)
	if err != nil {
		t.Fatal(err)
	}
	ch = p.start(agent.StartOptions{})
	w := p.accept()
	w.answer(w.expect("initialize"), hello2)
	w.answer(w.expect("session/new"), new2)
	second, err := p.result(ch)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []agent.Session{first, second} {
		if err := s.Send(t.Context(), agent.Turn{ID: "t", Text: "hi"}); err != nil {
			t.Fatal(err)
		}
	}
	if m := old.expect("session/prompt"); strings.Contains(string(m.Params), "idempotencyKey") {
		t.Errorf("the v1 session sent %s", m.Params)
	}
	if m := w.expect("session/prompt"); !strings.Contains(string(m.Params), "idempotencyKey") {
		t.Errorf("the v2 session sent %s", m.Params)
	}

	p.agent.SetPolicy(PolicyV2)
	go ask()
	probe = p.accept()
	probe.answer(probe.expect("initialize"), hello2)
	probe.answer(probe.expect("session/new"), strings.Replace(new2, `"s1"`, `"probe"`, 1))
	probe.fail(probe.expect("cursor/list_available_models"), -32601, "no")
	if m := probe.expect("session/set_config_option"); !strings.Contains(string(m.Params), `"type":"id"`) || !strings.Contains(string(m.Params), `"configId":"model"`) {
		t.Errorf("set option with %s", m.Params)
	} else {
		probe.answer(m, `{"configOptions":[]}`)
	}
	probe.answer(probe.expect("session/delete"), `{}`)
	if r := <-lists; r.err != nil {
		t.Errorf("Models = %+v", r)
	}
	probe.expect("session/close")
}
