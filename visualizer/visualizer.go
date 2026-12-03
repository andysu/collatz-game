// Package visualizer is the web observer of CAL (HANDOFF.md, section 4): a
// local HTTP server that shows the field, the records and the event feed of a
// running world in a browser. It only reads: nothing on the page changes the
// world.
//
// The server listens on 127.0.0.1 only and rejects requests whose Host header
// is not that address or localhost (protection against DNS rebinding).
//
// Endpoints (all GET):
//
//	/                    page
//	/static/...          page assets
//	/api/state           current snapshot: configuration, counters, cells
//	/api/organism/{id}   one living organism with its genome listing
//	/api/records         records set during the run, newest first
//	/api/events          recent events, newest last
//	/api/stream          server-sent events: "state" messages with the snapshot
//	                     and the events since the previous message
package visualizer

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/andysu/collatz-game/ecosystem"
)

//go:embed static
var staticFiles embed.FS

// ErrNotLoopback is returned by Listen for an address outside 127.0.0.1.
var ErrNotLoopback = errors.New("visualizer: the observer listens on 127.0.0.1 only")

// Buffer sizes.
const (
	MaxEvents  = 500 // recent events kept
	MaxRecords = 500 // records kept for the table
)

// StreamInterval is the minimum time between two stream messages to one client.
var StreamInterval = 100 * time.Millisecond

// Listen opens a TCP listener on addr, which must have the host 127.0.0.1
// (port 0 picks a free port).
func Listen(addr string) (net.Listener, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("visualizer: %w", err)
	}
	if host != "127.0.0.1" {
		return nil, fmt.Errorf("%w: %q", ErrNotLoopback, addr)
	}
	return net.Listen("tcp", addr)
}

// FieldConfig is the part of the world configuration the page needs. The
// field is a projection of the population slots (docs/ARCH.md 17.1, item 9):
// slot s is drawn at column s mod width, row s div width.
type FieldConfig struct {
	Slots              int    `json:"slots"`
	Width              int    `json:"width"`
	Height             int    `json:"height"`
	ReproduceThreshold int64  `json:"reproduce_threshold"`
	MinPopulation      int    `json:"min_population"`
	MaxAge             uint64 `json:"max_age"`
	Seed               uint64 `json:"seed"`
}

// Cell is one living organism on the field: [x, y, id, founder, energy,
// generation], where (x, y) is the projection of its slot. Arrays keep the
// snapshot small.
type Cell [6]int64

// Snapshot is the state shown on the page.
type Snapshot struct {
	Config  FieldConfig     `json:"config"`
	Stats   ecosystem.Stats `json:"stats"`
	Niches  int             `json:"niches"`
	Stopped string          `json:"stopped,omitempty"` // stop reason once the run has ended
	Freeze  []string        `json:"freeze,omitempty"`  // fired triggers when it froze
	Cells   []Cell          `json:"cells"`
}

// Organism is the detail view of one organism.
type Organism struct {
	ID         uint64 `json:"id"`
	Parent     uint64 `json:"parent"`
	Founder    uint64 `json:"founder"`
	Generation uint64 `json:"generation"`
	Born       uint64 `json:"born"`
	Age        uint64 `json:"age"`
	Slot       int    `json:"slot"`
	Energy     int64  `json:"energy"`
	Records    int    `json:"records"`
	GenomeHash string `json:"genome_hash"`
	GenomeLen  int    `json:"genome_len"`
	Genome     string `json:"genome"` // one instruction per line
}

// Record is one row of the records table.
type Record struct {
	Tick     uint64 `json:"tick"`
	Seq      uint64 `json:"seq"`
	Metric   string `json:"metric"`
	Start    string `json:"start"`
	Value    string `json:"value"`
	Organism uint64 `json:"organism"`
	Founder  uint64 `json:"founder"`
}

// Event is a world event with its position in the observer's event sequence.
type Event struct {
	N uint64 `json:"n"`
	ecosystem.Event
}

// Server collects the state of a running world and serves it. Emit and
// Observe implement runner.Observer and must be called from the goroutine
// that runs the world; the HTTP handlers may run concurrently.
type Server struct {
	mu        sync.RWMutex
	snap      Snapshot
	organisms map[uint64]ecosystem.Organism // copies; Genome.Code is never modified
	ages      map[uint64]uint64
	events    []Event // oldest first; only the last MaxEvents are served
	nextEvent uint64
	records   []Record // oldest first; only the last MaxRecords are served
	version   uint64
	changed   chan struct{} // closed and replaced on every Observe
}

// New returns an empty server.
func New() *Server {
	return &Server{changed: make(chan struct{}), organisms: map[uint64]ecosystem.Organism{}, ages: map[uint64]uint64{}}
}

// Emit records a world event.
func (s *Server) Emit(e ecosystem.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextEvent++
	s.events = keepLast(append(s.events, Event{N: s.nextEvent, Event: e}), MaxEvents)
	if e.Kind == ecosystem.EventRecord && e.Record != nil {
		r := Record{Tick: e.Tick, Seq: e.Record.Seq, Metric: string(e.Record.Metric), Start: e.Record.Start,
			Value: e.Record.Value, Organism: e.Organism, Founder: e.Founder}
		s.records = keepLast(append(s.records, r), MaxRecords)
	}
	return nil
}

// keepLast returns the last n elements of v. It copies only when v has grown
// to twice n, so appending stays cheap; the copy is a new array, so slices
// handed out earlier are never modified.
func keepLast[T any](v []T, n int) []T {
	if len(v) < 2*n {
		return v
	}
	return append([]T(nil), v[len(v)-n:]...)
}

// recent returns the last n elements of v (all of them if fewer).
func recent[T any](v []T, n int) []T { return v[max(0, len(v)-n):] }

// newestFirst returns the kept records, newest first, as a new slice.
func (s *Server) newestFirst() []Record {
	r := recent(s.records, MaxRecords)
	out := make([]Record, len(r))
	for i, x := range r {
		out[len(r)-1-i] = x
	}
	return out
}

// Projection returns the field size for n slots: the smallest square width
// that holds them and as many rows as needed.
func Projection(n int) (width, height int) {
	width = 1
	for width*width < n {
		width++
	}
	return width, (n + width - 1) / width
}

// Observe takes a snapshot of the world.
func (s *Server) Observe(w *ecosystem.World, niches int, stopped string, triggers []string) {
	cfg := w.Config()
	orgs := w.Organisms()
	width, height := Projection(cfg.Slots)
	snap := Snapshot{
		Config: FieldConfig{Slots: cfg.Slots, Width: width, Height: height, ReproduceThreshold: cfg.ReproduceThreshold,
			MinPopulation: cfg.MinPopulation, MaxAge: cfg.MaxAge, Seed: cfg.Seed},
		Stats:   w.Stats(),
		Niches:  niches,
		Stopped: stopped,
		Freeze:  triggers,
		Cells:   make([]Cell, len(orgs)),
	}
	byID := make(map[uint64]ecosystem.Organism, len(orgs))
	ages := make(map[uint64]uint64, len(orgs))
	for i, o := range orgs {
		snap.Cells[i] = Cell{int64(o.Slot % width), int64(o.Slot / width), int64(o.ID), int64(o.Founder), o.Energy, int64(o.Generation)}
		ages[o.ID] = o.Age() // the VM state is read here, in the world goroutine
		o.State = nil        // and never by the handlers
		byID[o.ID] = o
	}
	s.mu.Lock()
	s.snap, s.organisms, s.ages = snap, byID, ages
	s.version++
	close(s.changed)
	s.changed = make(chan struct{})
	s.mu.Unlock()
}

// Handler returns the HTTP handler. port is the listening port; requests
// must name 127.0.0.1:port or localhost:port as their host.
func (s *Server) Handler(port string) http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(staticFiles, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, static, "index.html")
	})
	// Responses are encoded under the lock and written after it is released:
	// a client that does not read must never block the world goroutine.
	locked := func(f func() any) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			s.mu.RLock()
			b, err := json.Marshal(f())
			s.mu.RUnlock()
			writeBytes(w, b, err)
		}
	}
	mux.Handle("GET /api/state", locked(func() any { return s.snap }))
	mux.HandleFunc("GET /api/organism/{id}", s.handleOrganism)
	mux.Handle("GET /api/records", locked(func() any { return s.newestFirst() }))
	mux.Handle("GET /api/events", locked(func() any { return nonNil(recent(s.events, MaxEvents)) }))
	mux.HandleFunc("GET /api/stream", s.handleStream)

	allowed := map[string]bool{"127.0.0.1:" + port: true, "localhost:" + port: true}
	if port == "80" { // browsers leave out the default port
		allowed["127.0.0.1"], allowed["localhost"] = true, true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowed[r.Host] {
			http.Error(w, "host not allowed", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' data:; frame-ancestors 'none'")
		h.Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}

func nonNil[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

func (s *Server) handleOrganism(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
	if err != nil || id == 0 {
		http.Error(w, "bad organism id", http.StatusBadRequest)
		return
	}
	s.mu.RLock()
	o, ok := s.organisms[id]
	age := s.ages[id]
	s.mu.RUnlock()
	if !ok {
		http.Error(w, "no living organism with this id", http.StatusNotFound)
		return
	}
	writeJSON(w, Organism{ID: o.ID, Parent: o.Parent, Founder: o.Founder, Generation: o.Generation, Born: o.Born,
		Age: age, Slot: o.Slot, Energy: o.Energy, Records: o.Records, GenomeHash: o.GenomeHash,
		GenomeLen: len(o.Genome.Code), Genome: o.Genome.String()})
}

// ledgerSeqNone stands for "no record yet" (ledger sequence numbers start at 0).
const ledgerSeqNone = ^uint64(0)

// streamMessage is the data of one "state" stream message.
type streamMessage struct {
	Snapshot
	Events  []Event  `json:"events"`            // events since the previous message (at most MaxEvents)
	Records []Record `json:"records,omitempty"` // the records table, when it changed
}

func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	var lastVersion, lastEvent uint64
	sentRecords, lastRecord := false, ledgerSeqNone
	for {
		s.mu.RLock()
		changed := s.changed
		var msg *streamMessage
		if s.version != lastVersion {
			m := streamMessage{Snapshot: s.snap, Events: []Event{}}
			for _, e := range recent(s.events, MaxEvents) {
				if e.N > lastEvent {
					m.Events = append(m.Events, e)
				}
			}
			if len(m.Events) > 0 {
				lastEvent = m.Events[len(m.Events)-1].N
			}
			head := ledgerSeqNone
			if len(s.records) > 0 {
				head = s.records[len(s.records)-1].Seq
			}
			if !sentRecords || head != lastRecord {
				m.Records, sentRecords, lastRecord = s.newestFirst(), true, head
			}
			lastVersion = s.version
			msg = &m
		}
		s.mu.RUnlock()
		if msg != nil {
			b, err := json.Marshal(msg)
			if err != nil {
				return
			}
			if _, err := fmt.Fprintf(w, "event: state\ndata: %s\n\n", b); err != nil {
				return
			}
			fl.Flush()
			select { // limit the message rate
			case <-r.Context().Done():
				return
			case <-time.After(StreamInterval):
			}
		}
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		}
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	b, err := json.Marshal(v)
	writeBytes(w, b, err)
}

func writeBytes(w http.ResponseWriter, b []byte, err error) {
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(b)
}

// Serve serves the observer on ln until ctx is cancelled. Open streams are
// closed on cancellation.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(ctx)
	srv := &http.Server{
		Handler:           s.Handler(port),
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx }, // ends open streams
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	err = srv.Serve(ln)
	stop()
	<-done
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
