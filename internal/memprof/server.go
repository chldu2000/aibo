package memprof

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strconv"
	"time"
)

// EnvAddr is the diagnostic listener's address, a loopback host and port
// ("127.0.0.1:0" picks a free port). Only a build with the memprof tag
// listens (see cmd/aibo); without the variable no build does.
const EnvAddr = "AIBO_MEMPROF_ADDR"

// ControlHeader must be on every POST to the listener: a web page cannot
// send it without the listener's consent, which it never gives.
const ControlHeader = "X-Aibo-Memprof"

// ErrNotLoopback is returned for a listener address that is not on this
// machine's loopback.
var ErrNotLoopback = errors.New("memprof: the diagnostic listener only listens on 127.0.0.1 or ::1")

// Endpoint is endpoint.json: where a run's listener listens, for the
// scripts, which check RunID before trusting it.
type Endpoint struct {
	Addr  string `json:"addr"`
	RunID string `json:"run_id"`
	PID   int    `json:"pid"`
}

// Server is the diagnostic listener: heap profiles, phases and snapshots
// of a run.
type Server struct {
	ln      net.Listener
	srv     *http.Server
	sampler *Sampler
	info    Info
	quit    func()
	done    chan struct{}
}

// ServerOptions configure Listen.
type ServerOptions struct {
	Addr    string
	Sampler *Sampler
	Build   Build
	// Quit asks the app to quit as the user would; nil refuses.
	Quit func()
}

// loopback resolves a listener address, refusing any other than loopback.
func loopback(addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("%w: %q: %v", ErrNotLoopback, addr, err)
	}
	switch host {
	case "localhost":
		host = "127.0.0.1"
	case "127.0.0.1", "::1":
	default:
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			return "", fmt.Errorf("%w: %q", ErrNotLoopback, addr)
		}
	}
	return net.JoinHostPort(host, port), nil
}

// Listen starts the listener and writes endpoint.json to the run's
// directory. A port in use fails: it never shares one with another
// instance.
func Listen(o ServerOptions) (*Server, error) {
	addr, err := loopback(o.Addr)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("memprof: listening on %s (is another instance there? use port 0 for a free one): %w", addr, err)
	}
	s := &Server{ln: ln, sampler: o.Sampler, quit: o.Quit, done: make(chan struct{})}
	s.info = CurrentInfo("", o.Build)
	if o.Sampler != nil {
		s.info.RunID = o.Sampler.RunID()
		if err := writeJSON(filepath.Join(o.Sampler.Dir(), EndpointFile), Endpoint{Addr: ln.Addr().String(), RunID: s.info.RunID, PID: s.info.PID}); err != nil {
			ln.Close()
			return nil, err
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /debug/pprof/{name}", s.profile)
	mux.HandleFunc("GET /memprof/info", s.infoHandler)
	mux.HandleFunc("POST /memprof/phase", s.control(s.phase))
	mux.HandleFunc("POST /memprof/snapshot", s.control(s.snapshot))
	mux.HandleFunc("POST /memprof/quit", s.control(s.quitHandler))
	s.srv = &http.Server{Handler: s.local(mux), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		defer close(s.done)
		s.srv.Serve(ln)
	}()
	return s, nil
}

// Addr is where the listener listens.
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Close stops the listener.
func (s *Server) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := s.srv.Shutdown(ctx)
	<-s.done
	return err
}

// local refuses requests whose Host is not the listener's own address, as
// a page that rebinds a domain to 127.0.0.1 would send.
func (s *Server) local(next http.Handler) http.Handler {
	_, port, _ := net.SplitHostPort(s.Addr())
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, p, err := net.SplitHostPort(r.Host)
		if err != nil || p != port || (host != "127.0.0.1" && host != "localhost" && host != "::1") {
			http.Error(w, "memprof: requests come from this machine only", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// control requires ControlHeader.
func (s *Server) control(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(ControlHeader) != "1" {
			http.Error(w, "memprof: set the "+ControlHeader+": 1 header", http.StatusForbidden)
			return
		}
		h(w, r)
	}
}

// profile serves a runtime profile, as net/http/pprof does: ?gc=1 collects
// first, ?debug=1 writes text.
func (s *Server) profile(w http.ResponseWriter, r *http.Request) {
	p := pprof.Lookup(r.PathValue("name"))
	if p == nil {
		http.Error(w, "memprof: no such profile", http.StatusNotFound)
		return
	}
	if r.FormValue("gc") == "1" {
		runtime.GC()
	}
	debug, _ := strconv.Atoi(r.FormValue("debug"))
	if debug == 0 {
		w.Header().Set("Content-Type", "application/octet-stream")
	} else {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	p.WriteTo(w, debug)
}

func (s *Server) infoHandler(w http.ResponseWriter, _ *http.Request) { writeJSONResponse(w, s.info) }

func (s *Server) phase(w http.ResponseWriter, r *http.Request) {
	if s.sampler == nil {
		http.Error(w, "memprof: not sampling", http.StatusConflict)
		return
	}
	kind := r.FormValue("kind")
	if kind == "" {
		kind = PhaseMark
	}
	p, err := s.sampler.Mark(kind, r.FormValue("name"), r.FormValue("detail"))
	if err != nil {
		http.Error(w, err.Error(), statusOf(err))
		return
	}
	writeJSONResponse(w, p)
}

func (s *Server) snapshot(w http.ResponseWriter, r *http.Request) {
	if s.sampler == nil {
		http.Error(w, "memprof: not sampling", http.StatusConflict)
		return
	}
	m, err := s.Snapshot(r.FormValue("name"), r.FormValue("gc") == "1")
	if err != nil {
		http.Error(w, err.Error(), statusOf(err))
		return
	}
	writeJSONResponse(w, m)
}

// Snapshot writes a heap snapshot to the run's snapshots directory and
// marks it on the timeline; a failure is marked too.
func (s *Server) Snapshot(name string, gc bool) (SnapshotMeta, error) {
	return TakeSnapshot(s.sampler, name, gc, s.info.Build)
}

// TakeSnapshot writes a heap snapshot of this process to the sampler's run
// and marks it (or its failure) on the timeline.
func TakeSnapshot(sm *Sampler, name string, gc bool, build Build) (SnapshotMeta, error) {
	m, err := WriteSnapshot(filepath.Join(sm.Dir(), SnapshotsDir), name, gc, CurrentInfo(sm.RunID(), build))
	if err != nil {
		if !errors.Is(err, ErrBadSnapshotName) {
			sm.Mark(PhaseFail, "snapshot "+name, err.Error())
		}
		return m, err
	}
	detail := m.File
	if gc {
		detail += " (gc)"
	}
	_, err = sm.Mark(PhaseSnapshot, name, detail)
	return m, err
}

func (s *Server) quitHandler(w http.ResponseWriter, _ *http.Request) {
	if s.quit == nil {
		http.Error(w, "memprof: this process cannot be asked to quit", http.StatusConflict)
		return
	}
	writeJSONResponse(w, map[string]bool{"quitting": true})
	go s.quit()
}

func statusOf(err error) int {
	switch {
	case errors.Is(err, ErrBadPhase), errors.Is(err, ErrBadSnapshotName):
		return http.StatusBadRequest
	case errors.Is(err, ErrStopped):
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}

func writeJSONResponse(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}
