package clientcore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"dolmetscher/internal/audio"
	"dolmetscher/proto"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestSessionTranslationsAndStop(t *testing.T) {
	speaking := true
	fs := newFakeServer(t, nil)
	fs.handle = func(_ int, c *websocket.Conn, _ proto.Msg) {
		ctx := context.Background()
		_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeReady, Session: "s1"})
		_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeActivity, Speaking: &speaking})
		_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeTranslation, Seq: 1, Text: "Hallo Welt.", LatencyMs: 420})
		_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeError, Message: "nur ein Hinweis"})
		fs.serve(ctx, c, func() {
			// Rest nach dem Stop-Signal, wie der echte Server
			_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeTranslation, Seq: 2, Text: "Der Rest."})
		})
	}
	e := newTestEngine(t, &fakeSource{})
	events, unsub := e.Subscribe()
	defer unsub()

	e.Start(Config{Server: fs.url(), Device: "a"})
	waitFor(t, "zwei Übersetzungen? erst eine", func() bool { return len(e.State().Entries) >= 1 })
	waitFor(t, "Audio beim Server", func() bool { fs.mu.Lock(); defer fs.mu.Unlock(); return fs.audio > 0 })
	waitFor(t, "Hinweis", func() bool { return strings.Contains(e.State().Detail, "nur ein Hinweis") })
	if !e.State().Speaking {
		t.Error("Speaking nicht gesetzt")
	}
	if !e.Running() {
		t.Error("Running = false während der Sitzung")
	}
	e.Stop(proto.StopBeenden)

	st := e.State()
	if st.Running || st.Status != "gestoppt" {
		t.Errorf("nach Stop: running=%v status=%q", st.Running, st.Status)
	}
	if len(st.Entries) != 2 || st.Entries[0].Text != "Hallo Welt." || st.Entries[0].LatencyMs != 420 || st.Entries[1].Text != "Der Rest." {
		t.Errorf("Einträge = %+v", st.Entries)
	}
	fs.mu.Lock()
	h, stops := fs.hellos[0], fs.stops
	fs.mu.Unlock()
	if h.Type != proto.TypeHello || h.Client != "testclient" || h.SampleRate != proto.SampleRate || h.Version != proto.Version {
		t.Errorf("hello = %+v", h)
	}
	if len(stops) != 1 || stops[0].Reason != proto.StopBeenden {
		t.Errorf("Stop-Signale = %+v", stops)
	}
	// Konfiguration wurde gespeichert
	if c := LoadConfig(e.Dir()); c.Server != fs.url() || c.Device != "a" {
		t.Errorf("gespeicherte Konfiguration = %+v", c)
	}
	// Ereignisse: running, status, speaking, translation, level kamen an
	seen := map[string]bool{}
	for done := false; !done; {
		select {
		case ev := <-events:
			seen[ev.Type] = true
		default:
			done = true
		}
	}
	for _, typ := range []string{EvRunning, EvStatus, EvSpeaking, EvTranslation} {
		if !seen[typ] {
			t.Errorf("Ereignis %q fehlt (gesehen: %v)", typ, seen)
		}
	}
}

func TestBusyThenReconnect(t *testing.T) {
	fs := newFakeServer(t, nil)
	fs.handle = func(n int, c *websocket.Conn, _ proto.Msg) {
		ctx := context.Background()
		if n == 1 {
			_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeBusy, Message: "belegt"})
			c.Close(websocket.StatusTryAgainLater, "belegt")
			return
		}
		_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeReady, Session: "s2"})
		fs.serve(ctx, c, nil)
	}
	e := newTestEngine(t, &fakeSource{})
	e.Start(Config{Server: fs.url()})
	waitFor(t, "zweite Verbindung läuft", func() bool { return strings.Contains(e.State().Detail, "Sitzung s2") })
	e.Stop(proto.StopBenutzer)
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.conns != 2 {
		t.Errorf("Verbindungen = %d, erwartet 2", fs.conns)
	}
}

func TestConnectionLostReconnects(t *testing.T) {
	fs := newFakeServer(t, nil)
	fs.handle = func(n int, c *websocket.Conn, _ proto.Msg) {
		ctx := context.Background()
		_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeReady, Session: "x"})
		if n == 1 {
			c.CloseNow() // Abbruch mitten in der Sitzung
			return
		}
		fs.serve(ctx, c, nil)
	}
	e := newTestEngine(t, &fakeSource{})
	e.Start(Config{Server: fs.url()})
	waitFor(t, "Wiederverbindung", func() bool { fs.mu.Lock(); defer fs.mu.Unlock(); return fs.conns >= 2 })
	e.Stop(proto.StopBenutzer)
}

// Die Wartezeit wächst bei „belegt“ und sofortigen Abbrüchen und beginnt nach einer stabilen Sitzung von vorn.
func TestBackoffResetsAfterStableSession(t *testing.T) {
	const minWait, maxWait = 10 * time.Millisecond, 500 * time.Millisecond
	endStable := make(chan struct{})
	fs := newFakeServer(t, nil)
	t.Cleanup(func() { close(endStable) }) // läuft vor dem Schließen des Testservers, auch im Fehlerfall
	fs.handle = func(n int, c *websocket.Conn, _ proto.Msg) {
		ctx := context.Background()
		if n == 2 { // lange verbunden, aber nie bereit: zählt nicht als stabile Sitzung
			time.Sleep(maxWait)
			_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeBusy, Message: "belegt"})
			return
		}
		_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeReady, Session: fmt.Sprintf("s%d", n)})
		switch n {
		case 1, 4: // sofortiger Abbruch
		case 3:
			<-endStable
		default:
			fs.serve(ctx, c, nil)
		}
	}
	e := newTestEngine(t, &fakeSource{})
	e.opt.MinBackoff, e.opt.MaxBackoff = minWait, maxWait
	events, unsub := e.Subscribe()
	defer unsub()

	e.Start(Config{Server: fs.url()})
	// Erst ab der Anzeige beim Client messen, dann stand die Sitzung dort sicher mindestens maxWait lang.
	waitFor(t, "dritte Verbindung läuft", func() bool { return strings.Contains(e.State().Detail, "Sitzung s3") })
	time.Sleep(maxWait)
	endStable <- struct{}{}
	waitFor(t, "fünfte Verbindung läuft", func() bool { return strings.Contains(e.State().Detail, "Sitzung s5") })
	e.Stop(proto.StopBenutzer)

	var waits []string
	for done := false; !done; {
		select {
		case ev := <-events:
			if st, ok := ev.Data.(StatusData); ok && st.Status == "getrennt" {
				_, wait, _ := strings.Cut(st.Detail, "neuer Versuch in ")
				waits = append(waits, wait)
			}
		default:
			done = true
		}
	}
	// Abbruch, belegt, stabile Sitzung (zurückgesetzt), Abbruch
	if got := strings.Join(waits, " "); got != "10ms 20ms 10ms 20ms" {
		t.Errorf("Wartezeiten = %s, erwartet 10ms 20ms 10ms 20ms", got)
	}
}

func TestServerErrorStopsWithoutRetry(t *testing.T) {
	fs := newFakeServer(t, func(_ int, c *websocket.Conn, _ proto.Msg) {
		_ = wsjson.Write(context.Background(), c, proto.Msg{Type: proto.TypeError, Message: "sample_rate falsch"})
	})
	e := newTestEngine(t, &fakeSource{})
	e.Start(Config{Server: fs.url()})
	waitFor(t, "Fehlerstatus", func() bool { st := e.State(); return !st.Running && st.Status == "fehler" })
	if d := e.State().Detail; !strings.Contains(d, "sample_rate falsch") {
		t.Errorf("Detail = %q", d)
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.conns != 1 {
		t.Errorf("Verbindungen = %d, erwartet 1 (kein neuer Versuch)", fs.conns)
	}
}

func TestUnreachableServerRetries(t *testing.T) {
	e := newTestEngine(t, &fakeSource{})
	e.Start(Config{Server: "ws://127.0.0.1:1/ws"})
	waitFor(t, "Status getrennt", func() bool { return e.State().Status == "getrennt" })
	if !e.Running() {
		t.Error("Engine sollte weiter versuchen")
	}
	e.Stop(proto.StopBenutzer)
	if e.Running() {
		t.Error("läuft nach Stop noch")
	}
}

func TestSourceError(t *testing.T) {
	e := newTestEngine(t, &fakeSource{err: errors.New("kein Gerät")})
	e.Start(Config{Server: "ws://127.0.0.1:1/ws"})
	waitFor(t, "Fehler der Quelle", func() bool { st := e.State(); return !st.Running && st.Detail == "kein Gerät" })
}

func TestEntriesAreCapped(t *testing.T) {
	fs := newFakeServer(t, nil)
	fs.handle = func(_ int, c *websocket.Conn, _ proto.Msg) {
		ctx := context.Background()
		_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeReady})
		for i := 1; i <= MaxEntries+5; i++ {
			_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeTranslation, Seq: i, Text: "x"})
		}
		fs.serve(ctx, c, nil)
	}
	e := newTestEngine(t, &fakeSource{})
	e.Start(Config{Server: fs.url()})
	waitFor(t, "letzter Eintrag", func() bool {
		en := e.State().Entries
		return len(en) > 0 && en[len(en)-1].Seq == MaxEntries+5
	})
	e.Stop(proto.StopBenutzer)
	en := e.State().Entries
	if len(en) != MaxEntries || en[0].Seq != 6 {
		t.Errorf("len=%d erster seq=%d", len(en), en[0].Seq)
	}
	e.Clear()
	if len(e.State().Entries) != 0 {
		t.Error("Clear hat nicht geleert")
	}
}

func TestDevicesAndFileMode(t *testing.T) {
	e := newTestEngine(t, &fakeSource{})
	if d := e.RefreshDevices(); len(d) != 1 || d[0].ID != "a" {
		t.Errorf("Geräte = %+v", d)
	}
	f := New(Options{Dir: t.TempDir(), File: "/tmp/probe.wav", CaptureDevices: func() ([]audio.Device, error) {
		t.Error("im Dateimodus dürfen keine Geräte abgefragt werden")
		return nil, nil
	}})
	if d := f.State().Devices; len(d) != 1 || d[0].Name != "Testdatei: probe.wav" {
		t.Errorf("Dateimodus-Geräte = %+v", d)
	}
	g := New(Options{Dir: t.TempDir(), CaptureDevices: func() ([]audio.Device, error) { return nil, errors.New("kein Audio") }})
	if g.State().Detail != "kein Audio" {
		t.Errorf("Detail = %q", g.State().Detail)
	}
}

func TestSubscribeUnsubscribe(t *testing.T) {
	e := newTestEngine(t, &fakeSource{})
	ch, unsub := e.Subscribe()
	e.Clear()
	select {
	case ev := <-ch:
		if ev.Type != EvCleared {
			t.Errorf("Ereignis = %q", ev.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("kein Ereignis")
	}
	unsub()
	unsub() // doppelt ist erlaubt
	e.Clear()
	select {
	case ev := <-ch:
		t.Errorf("nach Abmelden noch Ereignis %q", ev.Type)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestInstanceLock(t *testing.T) {
	addr := "127.0.0.1:18764"
	rel, err := AcquireInstance(addr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AcquireInstance(addr); err == nil {
		t.Error("zweite Sperre gelang")
	}
	rel()
	rel2, err := AcquireInstance(addr)
	if err != nil {
		t.Fatalf("nach Freigabe: %v", err)
	}
	rel2()
}
