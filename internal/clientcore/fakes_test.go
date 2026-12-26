package clientcore

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"dolmetscher/internal/audio"
	"dolmetscher/proto"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// fakeSource liefert alle 20 ms ein Stück Stille (oder den gegebenen Inhalt).
type fakeSource struct {
	err  error
	stop chan struct{}
}

func (s *fakeSource) Start(out chan<- []byte) error {
	if s.err != nil {
		return s.err
	}
	s.stop = make(chan struct{})
	stop := s.stop
	go func() {
		t := time.NewTicker(20 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				select {
				case out <- make([]byte, proto.SampleRate/50*2):
				default:
				}
			}
		}
	}()
	return nil
}

func (s *fakeSource) Stop() {
	if s.stop != nil {
		close(s.stop)
		s.stop = nil
	}
}

// fakeServer spielt den Dolmetscher-Server. handle bekommt jede Verbindung nach dem hello.
type fakeServer struct {
	t      *testing.T
	srv    *httptest.Server
	mu     sync.Mutex
	hellos []proto.Msg
	stops  []proto.Msg
	speech []proto.Msg // Umschaltungen der Sprachausgabe
	target []string    // Umschaltungen der Zielsprache
	audio  int         // empfangene Audio-Bytes
	conns  int
	handle func(n int, c *websocket.Conn, hello proto.Msg) // n = Nummer der Verbindung ab 1
}

func newFakeServer(t *testing.T, handle func(n int, c *websocket.Conn, hello proto.Msg)) *fakeServer {
	f := &fakeServer{t: t, handle: handle}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		var h proto.Msg
		if err := wsjson.Read(r.Context(), c, &h); err != nil {
			return
		}
		f.mu.Lock()
		f.conns++
		n := f.conns
		f.hellos = append(f.hellos, h)
		f.mu.Unlock()
		f.handle(n, c, h)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeServer) url() string { return "ws" + strings.TrimPrefix(f.srv.URL, "http") + "/ws" }

// serve liest Audio und Stop-Signal, bis die Verbindung endet; onStop wird beim Stop aufgerufen.
func (f *fakeServer) serve(ctx context.Context, c *websocket.Conn, onStop func()) {
	for {
		typ, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		if typ == websocket.MessageBinary {
			f.mu.Lock()
			f.audio += len(data)
			f.mu.Unlock()
			continue
		}
		var m proto.Msg
		if json.Unmarshal(data, &m) == nil && m.Type == proto.TypeSpeech {
			f.mu.Lock()
			f.speech = append(f.speech, m)
			f.mu.Unlock()
			continue
		}
		if m.Type == proto.TypeTargetLang {
			f.mu.Lock()
			f.target = append(f.target, m.TargetLang)
			f.mu.Unlock()
			continue
		}
		if m.Type == proto.TypeStop {
			f.mu.Lock()
			f.stops = append(f.stops, m)
			f.mu.Unlock()
			if onStop != nil {
				onStop()
			}
			c.Close(websocket.StatusNormalClosure, "")
			return
		}
	}
}

func newTestEngine(t *testing.T, src audio.Source) *Engine {
	t.Helper()
	return New(Options{
		Dir:       t.TempDir(),
		Name:      "testclient",
		Version:   "test",
		NewSource: func(string) audio.Source { return src },
		CaptureDevices: func() ([]audio.Device, error) {
			return []audio.Device{{ID: "a", Name: "Monitor of A", Default: true}}, nil
		},
		PlaybackDevices: func() ([]audio.Device, error) {
			return []audio.Device{{ID: "aout", Name: "A", Default: true}, {ID: "kh", Name: "Kopfhörer"}}, nil
		},
		NewOutput:  func(string) audio.Output { return outputs.next() },
		MaxBackoff: 50 * time.Millisecond,
	})
}

// fakeOutput merkt sich die Füllfunktion; der Test holt Audio selbst ab.
type fakeOutput struct {
	mu      sync.Mutex
	fill    func([]byte)
	err     error
	stopped bool
}

func (o *fakeOutput) Start(fill func([]byte)) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.err != nil {
		return o.err
	}
	o.fill = fill
	return nil
}

func (o *fakeOutput) Stop() { o.mu.Lock(); o.stopped = true; o.mu.Unlock() }

// pull holt ms Millisekunden Audio ab (nil, wenn die Ausgabe nicht läuft).
func (o *fakeOutput) pull(ms int) []byte {
	o.mu.Lock()
	f := o.fill
	o.mu.Unlock()
	if f == nil {
		return nil
	}
	b := make([]byte, ms*proto.SampleRate/1000*2)
	f(b)
	return b
}

// fakeOutputs verteilt die Ausgaben der Engines eines Tests (Tests laufen nicht parallel).
type fakeOutputs struct {
	mu   sync.Mutex
	all  []*fakeOutput
	fail error
}

func (f *fakeOutputs) next() *fakeOutput {
	f.mu.Lock()
	defer f.mu.Unlock()
	o := &fakeOutput{err: f.fail}
	f.all = append(f.all, o)
	return o
}

func (f *fakeOutputs) last() *fakeOutput {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.all) == 0 {
		return nil
	}
	return f.all[len(f.all)-1]
}

func (f *fakeOutputs) reset() { f.mu.Lock(); f.all, f.fail = nil, nil; f.mu.Unlock() }

var outputs = &fakeOutputs{}

// waitFor wartet, bis cond wahr ist (höchstens 5 s).
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("Zeitüberschreitung: %s", what)
}

func noDevices() ([]audio.Device, error) { return nil, nil }
