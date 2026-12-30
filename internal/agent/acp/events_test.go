package acp

import (
	"testing"
	"time"

	"github.com/chldu2000/aibo/internal/agent"
)

// drained reads s's events until they end.
func drained(t *testing.T, s agent.Session) {
	t.Helper()
	timeout := time.After(peerWait)
	for {
		select {
		case _, ok := <-s.Events():
			if !ok {
				return
			}
		case <-timeout:
			t.Fatal("the events did not end")
		}
	}
}

// The events end only after what is being sent was taken, or Close gave it up.
func TestEventsEndAfterSenders(t *testing.T) {
	for _, closing := range []bool{false, true} {
		s := &session{events: make(chan agent.Event), stopping: make(chan struct{})}
		sent, ended := make(chan struct{}), make(chan struct{})
		go func() { s.emit(agent.TurnEnded{}); close(sent) }()
		for s.sending.TryLock() { // until emit is in
			s.sending.Unlock()
			time.Sleep(time.Millisecond)
		}
		go func() { s.endEvents(); close(ended) }()
		select {
		case <-ended:
			t.Fatal("the events ended under a sender")
		case <-time.After(50 * time.Millisecond):
		}
		if closing {
			close(s.stopping)
		} else if _, ok := <-s.events; !ok {
			t.Fatal("the event was lost")
		}
		for _, ch := range []chan struct{}{sent, ended} {
			select {
			case <-ch:
			case <-time.After(peerWait):
				t.Fatal("the sender or the end is stuck")
			}
		}
		s.emit(agent.TurnEnded{}) // dropped
		if _, ok := <-s.events; ok {
			t.Error("an event after the end")
		}
	}
}

// The process ends while a stop waits for the Agent to begin what it may.
func TestV2ExitBeforeStopSettles(t *testing.T) {
	s, w := connected(t)
	w.answer(send(t, s, w, "one"), `{"messageId":"u1"}`)
	want(t, s, "delivered one")
	if err := s.Interrupt(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.expect("session/cancel")
	w.conn.Close()
	drained(t, s)
	time.Sleep(settleAfter + 100*time.Millisecond)
}

// The process ends before the session gives up on its commands: the timer,
// and a caller's own report, then come after the events ended.
func TestExitBeforeCommandsFallback(t *testing.T) {
	defer func(d time.Duration) { noCommandsAfter = d }(noCommandsAfter)
	noCommandsAfter = 300 * time.Millisecond
	for _, tc := range []struct {
		name   string
		policy Policy
		hello  string
	}{{"v1", PolicyV1, hello1}, {"v2", PolicyV2, hello2}} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPeers(t, tc.policy)
			ch := p.start(agent.StartOptions{})
			w := p.accept()
			w.answer(w.expect("initialize"), tc.hello)
			w.answer(w.expect("session/new"), `{"sessionId":"s1","configOptions":[
				{"id":"model","configId":"model","name":"Model","category":"model","type":"select","currentValue":"a","options":[{"value":"a","name":"A"}]}]}`)
			s, err := p.result(ch)
			if err != nil {
				t.Fatal(err)
			}
			w.conn.Close()
			drained(t, s)
			time.Sleep(noCommandsAfter + 100*time.Millisecond)
			// The timer firing just as the process ends, whatever it waits for.
			s.(*session).commands.tell(s.(*session), []agent.Command{}, true)
			if err := s.SetModel(t.Context(), "a", ""); err != nil {
				t.Errorf("SetModel = %v", err)
			}
		})
	}
}
