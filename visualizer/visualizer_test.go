package visualizer

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andysu/collatz-game/ecosystem"
	"github.com/andysu/collatz-game/evaluator"
	"github.com/andysu/collatz-game/ledger"
)

var fixed = func() time.Time { return time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC) }

// world returns a small world reporting to a new observer, already observed once.
func world(t *testing.T) (*ecosystem.World, *evaluator.Evaluator, *Server) {
	t.Helper()
	cfg := ecosystem.DefaultConfig
	cfg.Slots, cfg.InitialPopulation, cfg.MinPopulation, cfg.MaxAge = 120, 40, 10, 20
	ev, err := evaluator.New(evaluator.DefaultConfig, ledger.NewWriter(io.Discard, nil), fixed, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := New()
	w, err := ecosystem.New(cfg, ev, s)
	if err != nil {
		t.Fatal(err)
	}
	s.Observe(w, ev.Niches(), "", nil)
	return w, ev, s
}

func step(t *testing.T, w *ecosystem.World, ev *evaluator.Evaluator, s *Server, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if err := w.Step(); err != nil {
			t.Fatal(err)
		}
		s.Observe(w, ev.Niches(), "", nil)
	}
}

// serve starts the server on a free loopback port and returns its base URL.
func serve(t *testing.T, s *Server) (string, context.CancelFunc, chan error) {
	t.Helper()
	ln, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, ln) }()
	t.Cleanup(func() { cancel(); <-done })
	return "http://" + ln.Addr().String(), cancel, done
}

func get(t *testing.T, url string, v any) *http.Response {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if v != nil && res.StatusCode == http.StatusOK {
		if err := json.Unmarshal(body, v); err != nil {
			t.Fatalf("%s: %v", url, err)
		}
	}
	return res
}

func TestListenLoopbackOnly(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:0", ":0", "localhost:0", "[::1]:0", "192.168.1.1:0"} {
		if ln, err := Listen(addr); !errors.Is(err, ErrNotLoopback) {
			if ln != nil {
				ln.Close()
			}
			t.Errorf("%s: error = %v", addr, err)
		}
	}
	if _, err := Listen("127.0.0.1"); err == nil {
		t.Error("address without port accepted")
	}
	ln, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if ip := ln.Addr().(*net.TCPAddr).IP; !ip.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Fatalf("listening on %v", ip)
	}
}

func TestPageAndAssets(t *testing.T) {
	_, _, s := world(t)
	base, _, _ := serve(t, s)
	for path, ctype := range map[string]string{
		"/":                 "text/html",
		"/static/app.js":    "javascript",
		"/static/style.css": "text/css",
	} {
		res := get(t, base+path, nil)
		if res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Type"), ctype) {
			t.Errorf("%s: %d %s", path, res.StatusCode, res.Header.Get("Content-Type"))
		}
		for _, h := range []string{"Content-Security-Policy", "X-Content-Type-Options", "X-Frame-Options"} {
			if res.Header.Get(h) == "" {
				t.Errorf("%s: header %s missing", path, h)
			}
		}
	}
	for _, path := range []string{"/static/none.js", "/nothing", "/api/nothing"} {
		if res := get(t, base+path, nil); res.StatusCode != 404 {
			t.Errorf("%s: %d", path, res.StatusCode)
		}
	}
}

func TestProjection(t *testing.T) {
	for _, c := range []struct{ n, w, h int }{{1, 1, 1}, {2, 2, 1}, {4, 2, 2}, {5, 3, 2}, {120, 11, 11}, {1024, 32, 32}, {1025, 33, 32}} {
		if w, h := Projection(c.n); w != c.w || h != c.h || w*h < c.n {
			t.Errorf("Projection(%d) = %d×%d; want %d×%d", c.n, w, h, c.w, c.h)
		}
	}
}

func TestStateOrganismRecordsEvents(t *testing.T) {
	w, ev, s := world(t)
	step(t, w, ev, s, 30)
	base, _, _ := serve(t, s)

	var snap Snapshot
	get(t, base+"/api/state", &snap)
	st := w.Stats()
	if snap.Stats != st || len(snap.Cells) != st.Population || snap.Config.Slots != 120 || snap.Config.Width != 11 || snap.Config.Height != 11 || snap.Niches != ev.Niches() {
		t.Fatalf("state %+v", snap.Stats)
	}
	for _, c := range snap.Cells {
		o, ok := w.At(int(c[1])*snap.Config.Width + int(c[0]))
		if !ok || int64(o.ID) != c[2] || int64(o.Founder) != c[3] || o.Energy != c[4] || int64(o.Generation) != c[5] {
			t.Fatalf("cell %v does not match the world", c)
		}
	}

	o := w.Organisms()[0]
	var d Organism
	if res := get(t, fmt.Sprintf("%s/api/organism/%d", base, o.ID), &d); res.StatusCode != 200 {
		t.Fatal(res.StatusCode)
	}
	if d.ID != o.ID || d.Slot != o.Slot || d.Energy != o.Energy || d.Age != o.Age() || d.Genome != o.Genome.String() || d.GenomeLen != len(o.Genome.Code) {
		t.Fatalf("organism %+v", d)
	}
	// The page shows the age as tick − born; check that this holds.
	for _, o := range w.Organisms() {
		if o.Age() != st.Tick-o.Born {
			t.Fatalf("organism %d: age %d, tick %d, born %d", o.ID, o.Age(), st.Tick, o.Born)
		}
	}
	for path, code := range map[string]int{"abc": 400, "0": 400, "-1": 400, "99999999": 404, "18446744073709551616": 400} {
		if res := get(t, base+"/api/organism/"+path, nil); res.StatusCode != code {
			t.Errorf("/api/organism/%s: %d, want %d", path, res.StatusCode, code)
		}
	}

	var recs []Record
	get(t, base+"/api/records", &recs)
	if uint64(len(recs)) != min(st.Records, MaxRecords) {
		t.Fatalf("%d records, stats %d", len(recs), st.Records)
	}
	for i := 1; i < len(recs); i++ {
		if recs[i-1].Seq <= recs[i].Seq {
			t.Fatal("records not newest first")
		}
	}
	var evs []Event
	get(t, base+"/api/events", &evs)
	if len(evs) == 0 || len(evs) > MaxEvents {
		t.Fatalf("%d events", len(evs))
	}
	for i := 1; i < len(evs); i++ {
		if evs[i].N != evs[i-1].N+1 {
			t.Fatal("events not consecutive")
		}
	}
}

func TestMethodsAndHosts(t *testing.T) {
	_, _, s := world(t)
	base, _, _ := serve(t, s)
	res, err := http.Post(base+"/api/state", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST: %d", res.StatusCode)
	}
	port := base[strings.LastIndex(base, ":")+1:]
	for host, code := range map[string]int{
		"127.0.0.1:" + port:    200,
		"localhost:" + port:    200,
		"evil.example":         403,
		"evil.example:" + port: 403,
		"127.0.0.1:1":          403,
	} {
		req, _ := http.NewRequest("GET", base+"/api/state", nil)
		req.Host = host
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != code {
			t.Errorf("Host %q: %d, want %d", host, res.StatusCode, code)
		}
	}
}

// readMessage reads one server-sent "state" message.
func readMessage(t *testing.T, r *bufio.Reader) streamMessage {
	t.Helper()
	var event, data string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		line = strings.TrimRight(line, "\n")
		switch {
		case strings.HasPrefix(line, "event: "):
			event = line[len("event: "):]
		case strings.HasPrefix(line, "data: "):
			data = line[len("data: "):]
		case line == "" && data != "":
			if event != "state" {
				t.Fatalf("event %q", event)
			}
			var m streamMessage
			if err := json.Unmarshal([]byte(data), &m); err != nil {
				t.Fatal(err)
			}
			return m
		}
	}
}

func TestStream(t *testing.T) {
	old := StreamInterval
	StreamInterval = time.Millisecond
	t.Cleanup(func() { StreamInterval = old })

	w, ev, s := world(t)
	step(t, w, ev, s, 5)
	base, cancel, done := serve(t, s)
	res, err := http.Get(base + "/api/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatal(res.Header.Get("Content-Type"))
	}
	r := bufio.NewReader(res.Body)

	first := readMessage(t, r)
	// Records are sent in the first message and whenever they change; an
	// empty table is left out.
	if first.Stats.Tick != 5 || len(first.Events) == 0 || (first.Records == nil) != (w.Stats().Records == 0) {
		t.Fatalf("first message: tick %d, %d events, records %v", first.Stats.Tick, len(first.Events), first.Records != nil)
	}
	lastN := first.Events[len(first.Events)-1].N

	step(t, w, ev, s, 1)
	second := readMessage(t, r)
	if second.Stats.Tick != 6 || len(second.Cells) != w.Stats().Population {
		t.Fatalf("second message: tick %d", second.Stats.Tick)
	}
	for _, e := range second.Events {
		if e.N <= lastN || e.Tick != 6 {
			t.Fatalf("event %d (tick %d) repeated or from another tick", e.N, e.Tick)
		}
	}

	// The final observation carries the stop reason and the freeze triggers.
	s.Observe(w, ev.Niches(), "frozen", []string{"schedule", "economy"})
	if m := readMessage(t, r); m.Stopped != "frozen" || len(m.Freeze) != 2 || m.Freeze[1] != "economy" {
		t.Fatalf("stopped %q, freeze %v", m.Stopped, m.Freeze)
	}

	// Cancelling the server ends the open stream.
	cancel()
	select {
	case err := <-done:
		done <- err
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop with an open stream")
	}
}

// The world goroutine and HTTP handlers run at the same time (run with -race).
func TestConcurrentObserveAndServe(t *testing.T) {
	old := StreamInterval
	StreamInterval = time.Millisecond
	t.Cleanup(func() { StreamInterval = old })
	w, ev, s := world(t)
	base, _, _ := serve(t, s)
	var wg sync.WaitGroup
	ctx, stop := context.WithCancel(context.Background())
	wg.Add(1)
	go func() {
		defer wg.Done()
		req, _ := http.NewRequestWithContext(ctx, "GET", base+"/api/stream", nil)
		if res, err := http.DefaultClient.Do(req); err == nil {
			io.Copy(io.Discard, res.Body)
			res.Body.Close()
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		for ctx.Err() == nil {
			for _, p := range []string{"/api/state", "/api/records", "/api/events", "/api/organism/1"} {
				if res, err := http.Get(base + p); err == nil {
					io.Copy(io.Discard, res.Body)
					res.Body.Close()
				}
			}
		}
	}()
	step(t, w, ev, s, 60)
	stop()
	wg.Wait()
	var snap Snapshot
	get(t, base+"/api/state", &snap)
	if snap.Stats.Tick != 60 {
		t.Fatalf("tick %d", snap.Stats.Tick)
	}
}

// stuckWriter is a client that never reads: Write blocks until released.
type stuckWriter struct {
	h       http.Header
	writing chan struct{}
	release chan struct{}
}

func (w *stuckWriter) Header() http.Header { return w.h }
func (w *stuckWriter) WriteHeader(int)     {}
func (w *stuckWriter) Write(p []byte) (int, error) {
	close(w.writing)
	<-w.release
	return len(p), nil
}

// A response blocked in the network must not block the world goroutine.
func TestBlockedClientDoesNotBlockWorld(t *testing.T) {
	w, ev, s := world(t)
	h := s.Handler("1")
	for _, path := range []string{"/api/state", "/api/records", "/api/events", "/api/organism/1"} {
		sw := &stuckWriter{h: http.Header{}, writing: make(chan struct{}), release: make(chan struct{})}
		req, _ := http.NewRequest("GET", "http://127.0.0.1:1"+path, nil)
		go h.ServeHTTP(sw, req)
		select {
		case <-sw.writing:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: no write", path)
		}
		done := make(chan struct{})
		go func() { step(t, w, ev, s, 1); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: a blocked client stopped the world", path)
		}
		close(sw.release)
	}
}

// With the default port 80 browsers send the host without a port.
func TestPort80Host(t *testing.T) {
	_, _, s := world(t)
	h := s.Handler("80")
	for host, code := range map[string]int{"127.0.0.1": 200, "localhost": 200, "127.0.0.1:80": 200, "evil.example": 403} {
		req, _ := http.NewRequest("GET", "http://x/api/state", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != code {
			t.Errorf("Host %q: %d, want %d", host, rec.Code, code)
		}
	}
}

// The kept events and records stay bounded and in order over many ticks.
func TestBuffersBounded(t *testing.T) {
	s := New()
	for i := 0; i < 5*MaxEvents; i++ {
		s.Emit(ecosystem.Event{Tick: uint64(i), Kind: ecosystem.EventRecord, Organism: 1,
			Record: &ecosystem.RecordRef{Seq: uint64(i), Metric: "first_descent_time", Start: "3", Value: "1"}})
	}
	ev := recent(s.events, MaxEvents)
	recs := s.newestFirst()
	if len(ev) != MaxEvents || ev[len(ev)-1].N != 5*MaxEvents || len(s.events) >= 2*MaxEvents {
		t.Fatalf("events: %d kept, last %d, stored %d", len(ev), ev[len(ev)-1].N, len(s.events))
	}
	if len(recs) != MaxRecords || recs[0].Seq != 5*MaxEvents-1 || recs[len(recs)-1].Seq != 5*MaxEvents-MaxRecords {
		t.Fatalf("records: %d, first %d, last %d", len(recs), recs[0].Seq, recs[len(recs)-1].Seq)
	}
}
