package clientcore

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"dolmetscher/internal/audio"
	"dolmetscher/proto"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// reconnectServer trennt die erste Verbindung, sobald drop geschlossen wird. beforeReady (oder nil) läuft bei jeder
// Verbindung zwischen hello und ready.
func reconnectServer(t *testing.T, drop chan struct{}, beforeReady func(n int)) *fakeServer {
	f := newFakeServer(t, nil)
	f.handle = func(n int, c *websocket.Conn, _ proto.Msg) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		if beforeReady != nil {
			beforeReady(n)
		}
		_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeReady, Session: "s", Speech: &proto.Speech{Available: true, Voices: []string{"v1", "v2"}}})
		if n == 1 {
			go func() {
				select {
				case <-drop:
					c.CloseNow()
				case <-ctx.Done():
				}
			}()
		}
		f.serve(ctx, c, nil)
	}
	return f
}

// deviceOutputs merkt sich je Ausgabe das Gerät; block hält das Öffnen des Geräts blockDev an.
type deviceOutputs struct {
	mu       sync.Mutex
	open     []string // derzeit offene Geräte
	blockDev string
	entered  chan struct{}
	block    chan struct{}
}

type deviceOutput struct {
	d   *deviceOutputs
	dev string
}

func (o *deviceOutput) Start(func([]byte)) error {
	if o.dev == o.d.blockDev {
		o.d.entered <- struct{}{}
		<-o.d.block
	}
	o.d.mu.Lock()
	o.d.open = append(o.d.open, o.dev)
	o.d.mu.Unlock()
	return nil
}

func (o *deviceOutput) Stop() {
	o.d.mu.Lock()
	defer o.d.mu.Unlock()
	if i := slices.Index(o.d.open, o.dev); i >= 0 {
		o.d.open = slices.Delete(o.d.open, i, i+1)
	}
}

func (d *deviceOutputs) isOpen(devs ...string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Equal(d.open, devs)
}

func startReconnect(t *testing.T, f *fakeServer, d *deviceOutputs, sc SpeechConfig) *Engine {
	t.Helper()
	e := newTestEngine(t, &fakeSource{})
	e.opt.NewOutput = func(dev string) audio.Output { return &deviceOutput{d, dev} }
	e.opt.PlaybackDevices = func() ([]audio.Device, error) {
		return []audio.Device{{ID: "aout", Name: "A", Default: true}, {ID: "kh", Name: "Kopfhörer"}, {ID: "kh2", Name: "Kopfhörer 2"}}, nil
	}
	e.OutputDevices()
	e.Start(speechConfig(e, f.url(), sc))
	t.Cleanup(func() { e.Stop(proto.StopBenutzer) })
	waitFor(t, "verbunden", func() bool { return e.State().Status == "läuft" && e.State().Speech.Available })
	return e
}

func (f *fakeServer) waitConn(t *testing.T, e *Engine, n int) proto.Speech {
	t.Helper()
	waitFor(t, "Wiederverbindung", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		e.mu.Lock()
		defer e.mu.Unlock()
		return f.conns == n && e.conn != nil
	})
	f.mu.Lock()
	defer f.mu.Unlock()
	return *f.hellos[n-1].Speech
}

func TestReconnectKeepsSpeechOff(t *testing.T) {
	drop, d := make(chan struct{}), &deviceOutputs{}
	f := reconnectServer(t, drop, nil)
	e := startReconnect(t, f, d, SpeechConfig{Enabled: true, Device: "kh", Volume: 80})
	waitFor(t, "Ausgabe an", func() bool { return d.isOpen("kh") })
	_ = e.SetSpeech(SpeechConfig{Device: "kh", Volume: 80})
	close(drop)
	if h := f.waitConn(t, e, 2); h.Enabled {
		t.Error("abgeschaltete Sprachausgabe nach der Wiederverbindung wieder angefordert")
	}
	if !d.isOpen() || e.State().Speech.Active {
		t.Error("abgeschaltete Sprachausgabe spricht wieder")
	}
}

func TestReconnectKeepsSpeechSettings(t *testing.T) {
	drop, d := make(chan struct{}), &deviceOutputs{}
	f := reconnectServer(t, drop, nil)
	e := startReconnect(t, f, d, SpeechConfig{Device: "kh", Volume: 80, Voice: "v1"})
	_ = e.SetSpeech(SpeechConfig{Enabled: true, Device: "kh2", Volume: 0, Voice: "v2"})
	c := e.Config() // alles Übrige gilt erst ab dem nächsten Start, auch eine nur gespeicherte Sprachausgabe
	c.Server, c.Speech = "ws://127.0.0.1:1/ws", SpeechConfig{Device: "kh"}
	_ = e.SetConfig(c)
	close(drop)
	if h := f.waitConn(t, e, 2); !h.Enabled || h.Voice != "v2" {
		t.Errorf("hello nach der Wiederverbindung: %+v", h)
	}
	if !d.isOpen("kh2") {
		t.Errorf("offene Ausgaben: %v", d.open)
	}
	p := e.playerOf()
	if p == nil {
		t.Fatal("keine Wiedergabe")
	}
	p.Begin(1)
	p.Write(1, tone(300, 1000))
	b := make([]byte, 960)
	p.Fill(b)
	if slices.ContainsFunc(b, func(x byte) bool { return x != 0 }) || p.Playing() != 1 {
		t.Error("Lautstärke 0 gilt nach der Wiederverbindung nicht mehr")
	}
}

// Änderung zwischen hello und ready: Der Server muss sie noch erfahren.
func TestSpeechChangedDuringHandshake(t *testing.T) {
	drop, d := make(chan struct{}), &deviceOutputs{}
	hello, goOn := make(chan struct{}, 1), make(chan struct{})
	f := reconnectServer(t, drop, func(n int) {
		if n == 2 {
			hello <- struct{}{}
			<-goOn
		}
	})
	e := startReconnect(t, f, d, SpeechConfig{Enabled: true, Device: "kh", Volume: 80})
	close(drop)
	<-hello
	_ = e.SetSpeech(SpeechConfig{Device: "kh", Volume: 80})
	close(goOn)
	f.waitConn(t, e, 2)
	waitFor(t, "Server abgemeldet", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.speech) == 1 && !f.speech[0].Speech.Enabled
	})
	if !d.isOpen() {
		t.Errorf("offene Ausgaben: %v", d.open)
	}
}

// SetSpeech öffnet die Ausgabe noch, während die Verbindung endet: Sie darf nicht in die nächste Sitzung geraten.
func TestSetSpeechRacesWithDisconnect(t *testing.T) {
	drop := make(chan struct{})
	d := &deviceOutputs{blockDev: "kh", entered: make(chan struct{}, 1), block: make(chan struct{})}
	hello, goOn := make(chan struct{}, 1), make(chan struct{})
	f := reconnectServer(t, drop, func(n int) {
		if n == 2 {
			hello <- struct{}{}
			<-goOn
		}
	})
	e := startReconnect(t, f, d, SpeechConfig{Device: "kh", Volume: 80})
	set := make(chan struct{})
	go func() { _ = e.SetSpeech(SpeechConfig{Enabled: true, Device: "kh", Volume: 80}); close(set) }()
	<-d.entered
	close(drop)
	time.Sleep(200 * time.Millisecond) // Verbindung endet, während das Gerät noch öffnet
	close(d.block)
	<-set
	<-hello
	_ = e.SetSpeech(SpeechConfig{Enabled: true, Device: "kh2", Volume: 80})
	close(goOn)
	f.waitConn(t, e, 2)
	if !d.isOpen("kh2") {
		t.Errorf("offene Ausgaben: %v, erwartet nur kh2", d.open)
	}
}
