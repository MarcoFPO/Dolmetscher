// dolmetscher-client (Variante A, Web-Client): schneidet die Lautsprecher-Ausgabe mit, schickt sie an den
// Dolmetscher-Server und zeigt die Übersetzung (Vorgabe Deutsch) in einer lokalen Browser-Oberfläche.
// Die Logik liegt in internal/clientcore; hier ist nur die HTTP-Oberfläche.
package main

import (
	"embed"
	"flag"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"time"

	"dolmetscher/internal/clientcore"
	"dolmetscher/proto"
)

//go:embed web
var webFS embed.FS

var version = "dev"

func main() {
	server := flag.String("server", "", "Dolmetscher-Server, z. B. ws://server:8090/ws (sonst gespeicherter Wert)")
	listen := flag.String("listen", "127.0.0.1:8765", "Adresse der lokalen Oberfläche")
	noBrowser := flag.Bool("no-browser", false, "Browser nicht automatisch öffnen")
	file := flag.String("file", "", "statt Lautsprecher eine WAV-Datei in Echtzeit senden (Test)")
	autostart := flag.Bool("start", false, "sofort mit der Übersetzung beginnen")
	viewListen := flag.String("view-listen", "", "zusätzlich die reine Anzeige (nur lesen) unter dieser Adresse anbieten, z. B. 0.0.0.0:8766 für Tablet oder Beamer im LAN")
	flag.Parse()

	dir := clientcore.DefaultDir()
	clientcore.SetupLog(dir)
	ln, err := net.Listen("tcp", *listen)
	if err != nil { // läuft vermutlich schon: dessen Oberfläche zeigen
		log.Printf("Oberfläche: %v – öffne die laufende Instanz", err)
		if !*noBrowser {
			openBrowser("http://" + *listen + "/")
		}
		os.Exit(0)
	}
	release, err := clientcore.AcquireInstance("")
	if err != nil {
		log.Fatal(err) // z. B. der Fenster-Client läuft
	}
	defer release()

	e := clientcore.New(clientcore.Options{Dir: dir, Version: version, File: *file})
	if *server != "" {
		c := e.Config()
		c.Server = *server
		_ = e.SetConfig(c)
	}
	ui := &webUI{e: e, quit: func() { os.Exit(0) }}

	if *viewListen != "" {
		go func() {
			log.Printf("Anzeige (nur lesen): http://%s/", *viewListen)
			if err := http.ListenAndServe(*viewListen, ui.viewHandler()); err != nil {
				log.Printf("Anzeige unter %s nicht gestartet: %v", *viewListen, err)
			}
		}()
	}
	url := "http://" + ln.Addr().String() + "/"
	log.Printf("dolmetscher-client %s – Oberfläche: %s", version, url)
	if !*noBrowser {
		openBrowser(url)
	}
	if *autostart {
		go e.Start(e.Config())
	}
	// Strg+C, SIGTERM, SIGHUP: laufende Sitzung mit Stop-Signal (Grund "signal") sauber beenden
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, clientcore.StopSignals...)
	go func() {
		s := <-sig
		log.Printf("Signal %v – beende Sitzung", s)
		e.Stop(proto.StopSignal)
		release()
		os.Exit(0)
	}()
	log.Fatal(http.Serve(ln, ui.handler()))
}

func openBrowser(url string) {
	if err := clientcore.Open(url); err != nil {
		log.Printf("Browser nicht geöffnet (%v) – bitte %s aufrufen", err, url)
	}
}

// webUI stellt die Oberfläche und ihre JSON-Schnittstelle bereit.
type webUI struct {
	e    *clientcore.Engine
	quit func()
}

func (u *webUI) handler() http.Handler {
	static, _ := fs.Sub(webFS, "web")
	mux := http.NewServeMux()
	mux.Handle("/", http.FileServer(http.FS(static)))
	mux.HandleFunc("/api/state", u.handleState)
	mux.HandleFunc("POST /api/start", u.handleStart)
	mux.HandleFunc("POST /api/stop", u.handleStop)
	mux.HandleFunc("/api/devices", u.handleDevices)
	mux.HandleFunc("POST /api/clear", u.handleClear)
	mux.HandleFunc("POST /api/quit", u.handleQuit)
	mux.HandleFunc("/api/events", u.handleEvents)
	mux.HandleFunc("POST /api/config", u.handleConfig)
	mux.HandleFunc("POST /api/speech", u.handleSpeech)
	mux.HandleFunc("POST /api/target", u.handleTarget)
	mux.HandleFunc("GET /api/outputs", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, u.e.OutputDevices()) })
	mux.HandleFunc("POST /api/transcript/open", u.handleOpenTranscripts)
	mux.HandleFunc("/anzeige", serveFile(static, "anzeige.html"))
	return mux
}

// viewHandler ist die reine Anzeige für andere Geräte im LAN: nur Text und Laufzustand, keine Bedienung.
func (u *webUI) viewHandler() http.Handler {
	static, _ := fs.Sub(webFS, "web")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", serveFile(static, "anzeige.html"))
	mux.HandleFunc("GET /anzeige", serveFile(static, "anzeige.html"))
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, _ *http.Request) {
		st := u.e.State()
		writeJSON(w, map[string]any{"running": st.Running, "entries": publicEntries(st.Entries)})
	})
	mux.HandleFunc("GET /api/events", u.streamEvents(func(ev clientcore.Event) (clientcore.Event, bool) {
		switch ev.Type {
		case clientcore.EvTranslation:
			en := ev.Data.(clientcore.Entry)
			return clientcore.Event{Type: ev.Type, Data: publicEntries([]clientcore.Entry{en})[0]}, true
		case clientcore.EvRunning, clientcore.EvCleared:
			return ev, true
		}
		return ev, false
	}))
	return mux
}

// publicEntries entfernt, was die LAN-Anzeige nicht braucht (Originaltext).
func publicEntries(in []clientcore.Entry) []clientcore.Entry {
	out := make([]clientcore.Entry, len(in))
	for i, e := range in {
		out[i] = clientcore.Entry{Seq: e.Seq, Time: e.Time, Text: e.Text, Lang: e.Lang}
	}
	return out
}

func serveFile(fsys fs.FS, name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, fsys, name) }
}

func (u *webUI) handleConfig(w http.ResponseWriter, r *http.Request) {
	c := u.e.Config()
	if err := decodeJSON(r, &c); err != nil {
		http.Error(w, "ungültige Einstellungen: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := u.e.SetConfig(c); err != nil {
		http.Error(w, "nicht gespeichert: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, u.e.State())
}

// handleSpeech übernimmt die Einstellungen der Sprachausgabe sofort (auch während einer Sitzung).
func (u *webUI) handleSpeech(w http.ResponseWriter, r *http.Request) {
	sc := u.e.Config().Speech
	if err := decodeJSON(r, &sc); err != nil {
		http.Error(w, "ungültige Einstellungen: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := u.e.SetSpeech(sc); err != nil {
		http.Error(w, "nicht gespeichert: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, u.e.State())
}

// handleTarget wählt die Zielsprache (auch während einer Sitzung).
func (u *webUI) handleTarget(w http.ResponseWriter, r *http.Request) {
	var in struct {
		TargetLang string `json:"target_lang"`
	}
	if err := decodeJSON(r, &in); err != nil {
		http.Error(w, "ungültige Zielsprache: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := u.e.SetTargetLang(in.TargetLang); err != nil {
		http.Error(w, "Zielsprache: "+err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, u.e.State())
}

func (u *webUI) handleOpenTranscripts(w http.ResponseWriter, _ *http.Request) {
	if err := u.e.OpenTranscriptDir(); err != nil {
		http.Error(w, "Ordner nicht geöffnet: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (u *webUI) handleState(w http.ResponseWriter, _ *http.Request) { writeJSON(w, u.e.State()) }

func (u *webUI) handleDevices(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, u.e.RefreshDevices())
}

func (u *webUI) handleClear(w http.ResponseWriter, _ *http.Request) {
	u.e.Clear()
	writeJSON(w, map[string]bool{"ok": true})
}

func (u *webUI) handleQuit(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]bool{"ok": true})
	go func() {
		u.e.Stop(proto.StopBeenden)
		time.Sleep(200 * time.Millisecond)
		u.quit()
	}()
}

func (u *webUI) handleStart(w http.ResponseWriter, r *http.Request) {
	c := u.e.Config()
	if err := decodeJSON(r, &c); err != nil || c.Server == "" {
		http.Error(w, "server fehlt", http.StatusBadRequest)
		return
	}
	go u.e.Start(c)
	writeJSON(w, map[string]bool{"ok": true})
}

func (u *webUI) handleStop(w http.ResponseWriter, _ *http.Request) {
	go u.e.Stop(proto.StopBenutzer)
	writeJSON(w, map[string]bool{"ok": true})
}

func (u *webUI) handleEvents(w http.ResponseWriter, r *http.Request) {
	u.streamEvents(func(ev clientcore.Event) (clientcore.Event, bool) { return ev, true })(w, r)
}

// streamEvents liefert die Ereignisse als Server-Sent Events; filter wählt aus bzw. bereinigt.
func (u *webUI) streamEvents(filter func(clientcore.Event) (clientcore.Event, bool)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { u.sse(w, r, filter) }
}

func (u *webUI) sse(w http.ResponseWriter, r *http.Request, filter func(clientcore.Event) (clientcore.Event, bool)) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "kein Streaming", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	ch, unsub := u.e.Subscribe()
	defer unsub()
	_, _ = w.Write([]byte(": ok\n\n"))
	fl.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-ch:
			ev, ok := filter(ev)
			if !ok {
				continue
			}
			if err := writeEvent(w, ev); err != nil {
				return
			}
			fl.Flush()
		}
	}
}
