package audio

import (
	"errors"
	"sync"
	"testing"
	"time"
)

// fakeStreams spielt eine Aufnahme nach: fail lässt das Öffnen scheitern, broken das Lesen.
type fakeStreams struct {
	mu            sync.Mutex
	fail, broken  error
	tries, opened int
	closed        int
	reports       []error
}

func (f *fakeStreams) source(wait time.Duration) *reopeningSource {
	return &reopeningSource{wait: wait, open: f.openStream,
		report: func(err error) { f.mu.Lock(); f.reports = append(f.reports, err); f.mu.Unlock() }}
}

func (f *fakeStreams) openStream() (captureStream, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tries++
	if f.fail != nil {
		return nil, f.fail
	}
	f.opened++
	return &fakeStream{f}, nil
}

func (f *fakeStreams) set(fail, broken error) {
	f.mu.Lock()
	f.fail, f.broken = fail, broken
	f.mu.Unlock()
}

// wait wartet auf cond, ausgewertet unter der Sperre (höchstens 5 s).
func (f *fakeStreams) wait(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		f.mu.Lock()
		ok := cond()
		f.mu.Unlock()
		if ok {
			return
		}
	}
	t.Fatalf("Zeitüberschreitung: %s", what)
}

type fakeStream struct{ f *fakeStreams }

func (s *fakeStream) read() ([]byte, error) {
	time.Sleep(time.Millisecond)
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	return []byte{1, 2}, s.f.broken
}

func (s *fakeStream) close() { s.f.mu.Lock(); s.f.closed++; s.f.mu.Unlock() }

func TestReopenAfterReadError(t *testing.T) {
	f := &fakeStreams{}
	s := f.source(time.Millisecond)
	out := make(chan []byte, 1)
	if err := s.Start(out); err != nil {
		t.Fatal(err)
	}
	<-out
	lost, gone := errors.New("Gerät verloren"), errors.New("Dienst weg")
	f.set(gone, lost) // Lesen bricht ab, Öffnen scheitert mehrfach
	f.wait(t, "mehrere Versuche", func() bool { return f.tries >= 4 })
	f.set(nil, lost) // Öffnen geht, Lesen nicht: weiterhin derselbe Ausfall
	f.wait(t, "mehrfach geöffnet", func() bool { return f.opened >= 4 })
	f.wait(t, "genau eine Meldung", func() bool { return len(f.reports) == 1 && f.reports[0] == lost })
	f.set(nil, nil)
	f.wait(t, "läuft wieder", func() bool { return len(f.reports) == 2 && f.reports[1] == nil })
	for len(out) > 0 {
		<-out
	}
	select {
	case <-out:
	case <-time.After(5 * time.Second):
		t.Error("nach dem Neuöffnen kommt kein Audio")
	}
	s.Stop()
	s.Stop() // zweites Stop ist harmlos
	if f.closed != f.opened || len(f.reports) != 2 {
		t.Errorf("%d geöffnet, %d geschlossen, Meldungen %v", f.opened, f.closed, f.reports)
	}
}

func TestReopenStopWhileWaiting(t *testing.T) {
	f := &fakeStreams{broken: errors.New("Gerät verloren")}
	s := f.source(time.Hour)
	if err := s.Start(make(chan []byte, 1)); err != nil {
		t.Fatal(err)
	}
	f.wait(t, "Unterbrechung gemeldet", func() bool { return len(f.reports) == 1 })
	done := make(chan struct{})
	go func() { s.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop wartet die Pause ab")
	}
	if f.tries != 1 || f.closed != 1 {
		t.Errorf("%d Versuche, %d geschlossen", f.tries, f.closed)
	}
}

func TestReopenFirstStartFails(t *testing.T) {
	want := errors.New("altes Windows")
	f := &fakeStreams{fail: want}
	s := f.source(time.Millisecond)
	if err := s.Start(make(chan []byte, 1)); err != want {
		t.Errorf("Start: %v", err)
	}
	s.Stop()
	time.Sleep(20 * time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.tries != 1 || len(f.reports) != 0 { // Rückfall ist Sache der Engine
		t.Errorf("%d Versuche, Meldungen %v", f.tries, f.reports)
	}
}
