package memprof

import (
	"errors"
	"os"
)

// ErrNoListener is returned when EnvAddr asks for the diagnostic listener
// from a build without it.
var ErrNoListener = errors.New("memprof: " + EnvAddr + " is set, but this build has no diagnostic listener: build with -tags memprof")

// Session is the profiling of a running app: the sampler, the Agents'
// processes, and the listener when there is one.
type Session struct {
	Sampler *Sampler
	Server  *Server
	Agents  *Agents
	Build   Build
}

// LaunchOptions configure Launch.
type LaunchOptions struct {
	// Getenv reads the configuration; os.Getenv when nil.
	Getenv func(string) string
	// Listen is set by builds that may start the listener.
	Listen bool
	// Probes are added after the Go runtime's and this process's.
	Probes []Probe
	Extra  map[string]string
	Build  Build
	// Quit asks the app to quit (POST /memprof/quit).
	Quit    func()
	OnError func(error)
}

// Launch starts what the environment asks for: nothing, and a nil
// Session, when EnvDir is unset.
func Launch(o LaunchOptions) (*Session, error) {
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	c, on, err := ConfigFromEnv(o.Getenv)
	if !on || err != nil {
		return nil, err
	}
	addr := o.Getenv(EnvAddr)
	if addr != "" && !o.Listen {
		return nil, ErrNoListener
	}
	if addr != "" {
		if _, err := loopback(addr); err != nil {
			return nil, err
		}
	}
	if o.Build == (Build{}) {
		o.Build = CurrentBuild()
	}
	s := &Session{Agents: NewAgents(), Build: o.Build}
	probes := append([]Probe{GoRuntime{}, Process{PID: os.Getpid()}}, o.Probes...)
	s.Sampler, err = Start(Options{Config: c, Probes: probes, Tables: []Table{s.Agents}, Build: o.Build, Extra: o.Extra, OnError: o.OnError})
	if err != nil {
		s.Agents.Close()
		return nil, err
	}
	if addr != "" {
		if s.Server, err = Listen(ServerOptions{Addr: addr, Sampler: s.Sampler, Build: o.Build, Quit: o.Quit}); err != nil {
			s.Sampler.Mark(PhaseFail, "listen", err.Error())
			s.Stop()
			return nil, err
		}
	}
	return s, nil
}

// Stop stops listening and sampling, and writes the run's last state. It
// does nothing on a nil Session.
func (s *Session) Stop() error {
	if s == nil {
		return nil
	}
	if s.Server != nil {
		s.Server.Close()
	}
	err := s.Sampler.Stop()
	s.Agents.Close()
	return err
}
