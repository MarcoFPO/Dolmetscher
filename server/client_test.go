package main

// Echter Client-Kern gegen den echten Serverhandler, nur Spracherkennung, Übersetzung und Sprachausgabe sind Fakes.

import (
	"strings"
	"testing"
	"time"

	"dolmetscher/internal/audio"
	"dolmetscher/internal/clientcore"
	"dolmetscher/proto"
)

type silence struct{}

func (silence) Start(out chan<- []byte) error { // ein Stück genügt: fakeASR erkennt daraus zwei Sätze
	go func() {
		for i := 0; i < 20; i++ {
			out <- make([]byte, proto.SampleRate/10*2)
			time.Sleep(20 * time.Millisecond)
		}
	}()
	return nil
}
func (silence) Stop() {}

type muted struct{}

func (muted) Start(func([]byte)) error { return nil }
func (muted) Stop()                    {}

func TestClientSwitchesTargetLang(t *testing.T) {
	tts := fakeTTS()
	defer tts.Close()
	srv := setupServer(t, tts.URL)
	cfg.idle = 2 * time.Second // „Adiós“ erst nach dem Umschalten abschließen
	reqs, release := useLLM(t)
	e := clientcore.New(clientcore.Options{Dir: t.TempDir(), Name: "kern",
		NewSource:       func(string) audio.Source { return silence{} },
		NewOutput:       func(string) audio.Output { return muted{} },
		CaptureDevices:  func() ([]audio.Device, error) { return []audio.Device{{ID: "m", Name: "Monitor of A"}}, nil },
		PlaybackDevices: func() ([]audio.Device, error) { return []audio.Device{{ID: "kh", Name: "Kopfhörer"}}, nil }})
	wait := func(what string, ok func(clientcore.State) bool) clientcore.State {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			st := e.State()
			if ok(st) {
				return st
			}
			if time.Now().After(end) {
				t.Fatalf("%s: %+v, Hinweis %q", what, st.Target, st.Notice)
			}
		}
	}
	c := e.Config()
	c.Server, c.Device, c.TargetLang = "ws"+strings.TrimPrefix(srv.URL, "http"), "m", "en"
	c.Speech = clientcore.SpeechConfig{Enabled: true, Device: "kh"}
	e.Start(c)
	<-reqs // Satz 1 ist in Arbeit
	if err := e.SetTargetLang("pl"); err != nil {
		t.Fatal(err)
	}
	wait("Hinweis des Servers", func(st clientcore.State) bool {
		return st.Target.Active == "pl" && strings.Contains(st.Notice, "Für Polnisch gibt es keine Sprachausgabe")
	})
	release <- struct{}{}
	release <- struct{}{}
	st := wait("beide Sätze", func(st clientcore.State) bool { return len(st.Entries) == 2 })
	if a, b := st.Entries[0], st.Entries[1]; a.Text != "EN:Hola mundo." || a.Lang != "en" || b.Text != "PL:Adiós" || b.Lang != "pl" {
		t.Errorf("Sätze: %+v", st.Entries)
	}
	if err := e.SetTargetLang("de"); err != nil {
		t.Fatal(err)
	}
	wait("Hinweis zurückgenommen", func(st clientcore.State) bool { return st.Target.Active == "de" && st.Notice == "" })
	e.Stop(proto.StopBenutzer)
	if got := tts.languages(); got != "english" {
		t.Errorf("gufo-tts: %q, erwartet nur Satz 1", got)
	}
}
