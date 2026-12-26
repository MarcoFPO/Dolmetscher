package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dolmetscher/internal/audio"
	"dolmetscher/internal/clientcore"
	"dolmetscher/proto"
)

func newUI(t *testing.T) (*webUI, *httptest.Server, chan struct{}) {
	t.Helper()
	e := clientcore.New(clientcore.Options{Dir: t.TempDir(), Version: "t",
		CaptureDevices: func() ([]audio.Device, error) {
			return []audio.Device{{ID: "m", Name: "Monitor of X", Default: true}}, nil
		},
		PlaybackDevices: func() ([]audio.Device, error) {
			return []audio.Device{{ID: "x", Name: "X", Default: true}, {ID: "kh", Name: "Kopfhörer"}}, nil
		},
		NewOutput: func(string) audio.Output { return stubOutput{} },
		NewSource: func(string) audio.Source { return stubSource{} }})
	quit := make(chan struct{})
	u := &webUI{e: e, quit: func() { close(quit) }}
	srv := httptest.NewServer(u.handler())
	t.Cleanup(srv.Close)
	return u, srv, quit
}

func TestStateDevicesAndStatic(t *testing.T) {
	_, srv, _ := newUI(t)
	var st clientcore.State
	r, err := http.Get(srv.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	_ = json.NewDecoder(r.Body).Decode(&st)
	r.Body.Close()
	if st.Version != "t" || st.Config.Server != clientcore.DefaultServer || len(st.Devices) != 1 {
		t.Errorf("Zustand = %+v", st)
	}
	r, _ = http.Get(srv.URL + "/api/devices")
	var d []audio.Device
	_ = json.NewDecoder(r.Body).Decode(&d)
	r.Body.Close()
	if len(d) != 1 || d[0].ID != "m" {
		t.Errorf("Geräte = %+v", d)
	}
	r, _ = http.Get(srv.URL + "/")
	if r.StatusCode != 200 || !strings.Contains(r.Header.Get("Content-Type"), "text/html") {
		t.Errorf("Startseite: %d %s", r.StatusCode, r.Header.Get("Content-Type"))
	}
	r.Body.Close()
}

func TestStartValidationAndMethods(t *testing.T) {
	_, srv, _ := newUI(t)
	r, _ := http.Post(srv.URL+"/api/start", "application/json", strings.NewReader("kein json"))
	if r.StatusCode != http.StatusBadRequest {
		t.Errorf("ungültiger Start: %d", r.StatusCode)
	}
	r.Body.Close()
	r, _ = http.Get(srv.URL + "/api/start")
	if r.StatusCode == http.StatusOK { // nur POST startet
		t.Errorf("GET /api/start: %d", r.StatusCode)
	}
	r.Body.Close()
	r, _ = http.Post(srv.URL+"/api/stop", "", nil)
	if r.StatusCode != 200 {
		t.Errorf("Stop: %d", r.StatusCode)
	}
	r.Body.Close()
}

func TestStartRunsEngine(t *testing.T) {
	u, srv, _ := newUI(t)
	r, _ := http.Post(srv.URL+"/api/start", "application/json", strings.NewReader(`{"server":"ws://127.0.0.1:1/ws","device":"m"}`))
	r.Body.Close()
	deadline := time.Now().Add(3 * time.Second)
	for !u.e.Running() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if c := u.e.Config(); c.Server != "ws://127.0.0.1:1/ws" || c.Device != "m" {
		t.Errorf("Konfiguration = %+v", c)
	}
	u.e.Stop("benutzer")
}

func TestEventsAndClearAndQuit(t *testing.T) {
	_, srv, quit := newUI(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	sc.Scan() // ": ok"
	r, _ := http.Post(srv.URL+"/api/clear", "", nil)
	r.Body.Close()
	for sc.Scan() {
		if l := sc.Text(); strings.HasPrefix(l, "data: ") {
			if !strings.Contains(l, `"type":"cleared"`) {
				t.Errorf("Ereignis = %s", l)
			}
			break
		}
	}
	r, _ = http.Post(srv.URL+"/api/quit", "", nil)
	r.Body.Close()
	select {
	case <-quit:
	case <-time.After(3 * time.Second):
		t.Error("quit nicht aufgerufen")
	}
}

type stubSource struct{}

func (stubSource) Start(chan<- []byte) error { return nil }
func (stubSource) Stop()                     {}

func TestConfigEndpoint(t *testing.T) {
	u, srv, _ := newUI(t)
	r, _ := http.Post(srv.URL+"/api/config", "application/json", strings.NewReader(`{"exclude_own":true,"transcript":{"enabled":true,"text":true,"original":true,"dir":"/tmp/x"}}`))
	var st clientcore.State
	_ = json.NewDecoder(r.Body).Decode(&st)
	r.Body.Close()
	c := u.e.Config()
	if !c.ExcludeOwn || !c.Transcript.Enabled || !c.Transcript.Original || c.Transcript.Dir != "/tmp/x" || c.Server != clientcore.DefaultServer {
		t.Errorf("Konfiguration %+v", c)
	}
	if st.TranscriptDir != "/tmp/x" {
		t.Errorf("Antwort TranscriptDir %q", st.TranscriptDir)
	}
	r, _ = http.Post(srv.URL+"/api/config", "application/json", strings.NewReader(`{`))
	if r.StatusCode != http.StatusBadRequest {
		t.Errorf("ungültig: %d", r.StatusCode)
	}
	r.Body.Close()
	r, _ = http.Get(srv.URL + "/anzeige")
	if r.StatusCode != 200 {
		t.Errorf("/anzeige: %d", r.StatusCode)
	}
	r.Body.Close()
}

func TestViewHandlerIsReadOnly(t *testing.T) {
	u, _, _ := newUI(t)
	view := httptest.NewServer(u.viewHandler())
	defer view.Close()
	r, _ := http.Get(view.URL + "/api/state")
	var m map[string]any
	_ = json.NewDecoder(r.Body).Decode(&m)
	r.Body.Close()
	if _, ok := m["config"]; ok || m["running"] != false {
		t.Errorf("Anzeige-Zustand gibt zu viel preis: %v", m)
	}
	for _, p := range []string{"/", "/anzeige"} {
		r, _ := http.Get(view.URL + p)
		body := make([]byte, 200)
		n, _ := r.Body.Read(body)
		r.Body.Close()
		if r.StatusCode != 200 || !strings.Contains(string(body[:n]), "Anzeige") {
			t.Errorf("%s: %d", p, r.StatusCode)
		}
	}
	for _, p := range []string{"/api/start", "/api/stop", "/api/quit", "/api/config", "/api/clear", "/api/target"} {
		r, _ := http.Post(view.URL+p, "application/json", strings.NewReader("{}"))
		r.Body.Close()
		if r.StatusCode < 400 {
			t.Errorf("Anzeige erlaubt %s (%d)", p, r.StatusCode)
		}
	}
	if pe := publicEntries([]clientcore.Entry{{Seq: 1, Text: "a", Original: "geheim", Lang: "en"}}); pe[0].Original != "" || pe[0].Lang != "en" {
		t.Errorf("Anzeige: %+v", pe[0])
	}
}

func TestViewEventsFiltered(t *testing.T) {
	u, _, _ := newUI(t)
	view := httptest.NewServer(u.viewHandler())
	defer view.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, view.URL+"/api/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	sc.Scan()
	go func() {
		time.Sleep(50 * time.Millisecond)
		_ = u.e.SetConfig(u.e.Config()) // erzeugt kein Ereignis
		u.e.RefreshDevices()
		u.e.Clear() // erlaubt
	}()
	for sc.Scan() {
		if l := sc.Text(); strings.HasPrefix(l, "data: ") {
			if !strings.Contains(l, `"cleared"`) {
				t.Errorf("unerwartetes Ereignis %s", l)
			}
			return
		}
	}
	t.Error("kein Ereignis")
}

type stubOutput struct{}

func (stubOutput) Start(func([]byte)) error { return nil }
func (stubOutput) Stop()                    {}

func TestSpeechEndpoints(t *testing.T) {
	u, srv, _ := newUI(t)
	r, err := http.Get(srv.URL + "/api/outputs")
	if err != nil {
		t.Fatal(err)
	}
	var outs []audio.Device
	_ = json.NewDecoder(r.Body).Decode(&outs)
	r.Body.Close()
	if len(outs) != 2 || outs[1].ID != "kh" {
		t.Errorf("Ausgabegeräte: %+v", outs)
	}
	// Standard-Ausgabe = mitgeschnittenes Gerät (Monitor of X): gesperrt
	r, err = http.Post(srv.URL+"/api/speech", "application/json", strings.NewReader(`{"enabled":true,"device":"","volume":40}`))
	if err != nil {
		t.Fatal(err)
	}
	var st clientcore.State
	_ = json.NewDecoder(r.Body).Decode(&st)
	r.Body.Close()
	if r.StatusCode != 200 || st.Speech.Blocked == "" || st.Config.Speech.Volume != 40 || !st.Config.Speech.Enabled {
		t.Errorf("Sperre: %d %+v %+v", r.StatusCode, st.Speech, st.Config.Speech)
	}
	// Teilangaben behalten den Rest
	r, _ = http.Post(srv.URL+"/api/speech", "application/json", strings.NewReader(`{"device":"kh"}`))
	st = clientcore.State{}
	_ = json.NewDecoder(r.Body).Decode(&st)
	r.Body.Close()
	if st.Speech.Blocked != "" || st.Config.Speech.Volume != 40 || st.Config.Speech.Device != "kh" {
		t.Errorf("Kopfhörer: %+v %+v", st.Speech, st.Config.Speech)
	}
	// gespeichertes Gerät nicht mehr vorhanden: bleibt gespeichert, mit eigenem Hinweis
	r, _ = http.Post(srv.URL+"/api/speech", "application/json", strings.NewReader(`{"device":"weg"}`))
	st = clientcore.State{}
	_ = json.NewDecoder(r.Body).Decode(&st)
	r.Body.Close()
	if st.Speech.Blocked != clientcore.OutputMissingNotice || st.Config.Speech.Device != "weg" {
		t.Errorf("fehlendes Gerät: %+v %+v", st.Speech, st.Config.Speech)
	}
	if c := u.e.Config().Speech; !c.Enabled {
		t.Error("nicht gespeichert")
	}
	r, _ = http.Post(srv.URL+"/api/speech", "application/json", strings.NewReader(`kaputt`))
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest {
		t.Errorf("ungültiges JSON: %d", r.StatusCode)
	}
}

func TestTargetEndpoint(t *testing.T) {
	u, srv, _ := newUI(t)
	post := func(path, body string) (int, clientcore.State) {
		r, err := http.Post(srv.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var st clientcore.State
		_ = json.NewDecoder(r.Body).Decode(&st)
		return r.StatusCode, st
	}
	if st := u.e.State(); st.Target.Wanted != "de" || len(st.Target.Languages) != len(proto.Languages) {
		t.Errorf("vor dem ersten Verbinden: %+v", st.Target)
	}
	if code, st := post("/api/target", `{"target_lang":"pl"}`); code != 200 || st.Target.Wanted != "pl" || st.Target.WantedName != "Polnisch" || st.Config.TargetLang != "pl" {
		t.Errorf("Polnisch: %d %+v", code, st.Target)
	}
	for _, body := range []string{`{"target_lang":"xx"}`, `{}`, `kaputt`} {
		if code, _ := post("/api/target", body); code != http.StatusBadRequest {
			t.Errorf("%s: %d", body, code)
		}
	}
	if c := clientcore.LoadConfig(u.e.Dir()); c.TargetLang != "pl" {
		t.Errorf("gespeichert: %q", c.TargetLang)
	}
}
