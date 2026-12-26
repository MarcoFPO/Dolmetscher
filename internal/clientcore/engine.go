package clientcore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"sync"
	"time"

	"dolmetscher/internal/audio"
	"dolmetscher/proto"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// Ereignistypen für Subscribe.
const (
	EvStatus        = "status"         // StatusData
	EvRunning       = "running"        // bool
	EvTranslation   = "translation"    // Entry
	EvSpeaking      = "speaking"       // bool
	EvLevel         = "level"          // float64, dBFS
	EvCleared       = "cleared"        // nil
	EvNotice        = "notice"         // string: Hinweis, z. B. Schreibfehler der Mitschrift ("" = keiner)
	EvTranscript    = "transcript"     // []string: Dateien der laufenden Mitschrift
	EvSpeech        = "speech"         // SpeechState
	EvSpeechSkipped = "speech_skipped" // int: seq eines nicht gesprochenen Satzes
	EvTarget        = "target"         // TargetState
)

// Event wird an alle Abonnenten verteilt (JSON wie bisher an die Web-Oberfläche).
type Event struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

// StatusData beschreibt den Verbindungszustand.
type StatusData struct {
	Status string `json:"status"` // bereit | verbinde | läuft | getrennt | gestoppt | fehler
	Detail string `json:"detail"`
}

// Entry ist eine empfangene Übersetzung.
type Entry struct {
	Seq       int    `json:"seq"`
	Time      string `json:"time"`
	Text      string `json:"text"`
	Original  string `json:"original,omitempty"`
	Lang      string `json:"lang"` // Sprache von Text, ISO 639-1
	LatencyMs int64  `json:"latency_ms"`
	AudioMs   int64  `json:"audio_ms,omitempty"`

	SpeechSkipped bool `json:"speech_skipped,omitempty"` // Sprachausgabe übersprungen (Rückstau, Fehler)
}

// State ist der vollständige Zustand (für den ersten Aufbau einer Oberfläche).
type State struct {
	Running  bool           `json:"running"`
	Status   string         `json:"status"`
	Detail   string         `json:"detail"`
	Speaking bool           `json:"speaking"`
	Level    float64        `json:"level"`
	Config   Config         `json:"config"`
	Devices  []audio.Device `json:"devices"`
	File     string         `json:"file,omitempty"`
	Version  string         `json:"version"`
	Entries  []Entry        `json:"entries"`
	Notice   string         `json:"notice"`

	TranscriptDir   string   `json:"transcript_dir"`   // wirksamer Ordner der Mitschriften
	TranscriptFiles []string `json:"transcript_files"` // Dateien der laufenden bzw. letzten Mitschrift

	OutputDevices []audio.Device `json:"output_devices"` // Ausgabegeräte der Sprachausgabe
	Speech        SpeechState    `json:"speech"`
	Target        TargetState    `json:"target"` // Zielsprache

	ExcludeOwnAvailable bool `json:"exclude_own_available"` // Aufnahme ohne eigene Sprachausgabe wählbar (nur Windows)
}

// MaxEntries begrenzt die im Speicher gehaltenen Übersetzungen.
const MaxEntries = 2000

// Options steuern eine Engine. Leere Felder bekommen Vorgaben.
type Options struct {
	Dir     string // Konfigordner (config.json), Vorgabe DefaultDir()
	Name    string // Client-Name im hello, Vorgabe Rechnername
	Version string // Client-Version
	File    string // statt Lautsprecher eine WAV-Datei senden (Test)

	// Für Tests austauschbar:
	NewSource       func(device string) audio.Source
	NewOwnExcluded  func(report func(error)) audio.Source // Aufnahme ohne eigene Sprachausgabe, nil = nicht verfügbar
	CaptureDevices  func() ([]audio.Device, error)
	NewOutput       func(device string) audio.Output
	PlaybackDevices func() ([]audio.Device, error)
	MinBackoff      time.Duration // erste Wartezeit zwischen Verbindungsversuchen, Vorgabe 1 s
	MaxBackoff      time.Duration // längste Wartezeit zwischen Verbindungsversuchen, Vorgabe 15 s
}

// Engine hält Sitzung und Zustand eines Clients. Alle Methoden sind nebenläufig nutzbar.
type Engine struct {
	opt Options

	mu     sync.Mutex
	st     State
	cancel context.CancelCauseFunc
	done   chan struct{}
	subs   map[chan Event]struct{}
	tr     *transcript // laufende Mitschrift (nil = aus)
	cap    *capture    // laufende Aufnahme (nil = keine)
	notice string      // Hinweis aus setNotice; st.Notice stellt lost voran und hängt st.Target.Hint an
	lost   string      // Hinweis auf eine unterbrochene Aufnahme ("" = keine)

	onlyGerman bool   // verbundener Server kennt keine Zielsprachen
	targetMsg  string // Hinweis des Servers zur Zielsprache
	speechOn   bool   // Server soll sprechen (zuletzt gesendet)

	// spMu ordnet SetSpeech, SetTargetLang sowie Beginn und Ende einer Verbindung: Sonst könnte SetSpeech die Ausgabe erst nach dem
	// Ende der Verbindung öffnen, und die nächste spräche ungeprüft darauf weiter. Wird vor mu gesperrt.
	spMu   sync.Mutex
	speech SpeechConfig    // Sprachausgabe der laufenden Sitzung: vom Start bzw. zuletzt aus SetSpeech
	conn   *websocket.Conn // laufende Verbindung (für das Umschalten von Sprachausgabe und Zielsprache)
	out    audio.Output    // offene Sprachausgabe
	outDev string          // Gerät von out
	player *audio.Player
}

// New erstellt eine Engine und lädt die gespeicherte Konfiguration.
func New(opt Options) *Engine {
	if opt.Dir == "" {
		opt.Dir = DefaultDir()
	}
	if opt.Name == "" {
		opt.Name = hostname()
	}
	if opt.Version == "" {
		opt.Version = "dev"
	}
	if opt.MinBackoff == 0 {
		opt.MinBackoff = time.Second
	}
	if opt.MaxBackoff == 0 {
		opt.MaxBackoff = 15 * time.Second
	}
	if opt.NewSource == nil {
		opt.NewSource = func(device string) audio.Source {
			if opt.File != "" {
				return &audio.FileSource{Path: opt.File}
			}
			return &audio.DeviceSource{ID: device}
		}
	}
	if opt.NewOwnExcluded == nil && audio.OwnExcludedSupported {
		opt.NewOwnExcluded = audio.NewOwnExcludedSource
	}
	if opt.CaptureDevices == nil {
		opt.CaptureDevices = audio.CaptureDevices
	}
	if opt.NewOutput == nil {
		opt.NewOutput = func(device string) audio.Output { return &audio.DeviceOutput{ID: device} }
	}
	if opt.PlaybackDevices == nil {
		opt.PlaybackDevices = audio.PlaybackDevices
	}
	e := &Engine{opt: opt, subs: map[chan Event]struct{}{}}
	e.st = State{Status: "bereit", Version: opt.Version, Config: LoadConfig(opt.Dir), File: opt.File, Level: -90}
	e.st.TranscriptDir = e.st.Config.Transcript.TranscriptDir(opt.Dir)
	e.st.Target.Languages = proto.Languages
	e.setWantedLang(e.st.Config.TargetLang)
	e.st.ExcludeOwnAvailable = opt.NewOwnExcluded != nil && opt.File == ""
	e.refreshDevicesLocked()
	e.st.OutputDevices, _ = opt.PlaybackDevices()
	return e
}

// Dir ist der Konfigordner der Engine.
func (e *Engine) Dir() string { return e.opt.Dir }

// State liefert eine Kopie des Zustands.
func (e *Engine) State() State {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.st
	s.Devices = append([]audio.Device(nil), e.st.Devices...)
	s.Entries = append([]Entry(nil), e.st.Entries...)
	s.OutputDevices = append([]audio.Device(nil), e.st.OutputDevices...)
	s.Speech.Voices = append([]string(nil), e.st.Speech.Voices...)
	s.Target = e.st.Target.clone()
	return s
}

// Config liefert die aktuelle Konfiguration.
func (e *Engine) Config() Config {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.st.Config
}

// SetConfig übernimmt und speichert eine Konfiguration (wirksam beim nächsten Start).
func (e *Engine) SetConfig(c Config) error {
	if c.Server == "" {
		c.Server = DefaultServer
	}
	if c.TargetLang == "" {
		c.TargetLang = proto.DefaultLang
	}
	e.mu.Lock()
	e.st.Config = c
	e.st.TranscriptDir = c.Transcript.TranscriptDir(e.opt.Dir)
	e.mu.Unlock()
	return SaveConfig(e.opt.Dir, c)
}

// Subscribe liefert einen Kanal mit allen Ereignissen und eine Funktion zum Abmelden.
// Langsame Abonnenten verlieren Ereignisse, statt die Engine aufzuhalten.
func (e *Engine) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 256)
	e.mu.Lock()
	e.subs[ch] = struct{}{}
	e.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			e.mu.Lock()
			delete(e.subs, ch)
			e.mu.Unlock()
		})
	}
}

func (e *Engine) publish(typ string, v any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.publishLocked(typ, v)
}

func (e *Engine) publishLocked(typ string, v any) {
	ev := Event{Type: typ, Data: v}
	for ch := range e.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (e *Engine) setStatus(status, detail string) {
	e.mu.Lock()
	e.st.Status, e.st.Detail = status, detail
	e.mu.Unlock()
	log.Printf("status: %s %s", status, detail)
	e.publish(EvStatus, StatusData{status, detail})
}

// setNotice zeigt einen Hinweis an, der nicht vom Verbindungsstatus überschrieben wird ("" löscht ihn).
func (e *Engine) setNotice(msg string) { e.updateNotice(func() { e.notice = msg }) }

// updateNotice ändert mit set (unter der Sperre) einen Teil des Hinweises und zeigt das Ergebnis an. Die Hinweise auf
// eine unterbrochene Aufnahme und zur Zielsprache stehen getrennt, damit keiner die anderen verdrängt.
func (e *Engine) updateNotice(set func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	set()
	msg := joinNotice(joinNotice(e.lost, e.notice), e.st.Target.Hint)
	if e.st.Notice == msg {
		return
	}
	e.st.Notice = msg
	if msg != "" {
		log.Printf("hinweis: %s", msg)
	}
	e.publishLocked(EvNotice, msg) // unter der Sperre, damit die Reihenfolge bei gleichzeitigen Änderungen stimmt
}

// RefreshDevices liest die Quellen und die Ausgabegeräte neu ein.
func (e *Engine) RefreshDevices() []audio.Device {
	e.OutputDevices()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.refreshDevicesLocked()
	return append([]audio.Device(nil), e.st.Devices...)
}

func (e *Engine) refreshDevicesLocked() {
	if e.opt.File != "" {
		e.st.Devices = []audio.Device{{ID: "", Name: "Testdatei: " + baseName(e.opt.File), Default: true}}
		return
	}
	devs, err := e.opt.CaptureDevices()
	if err != nil {
		e.st.Detail = err.Error()
	}
	e.st.Devices = devs
}

// Clear verwirft die angezeigten Übersetzungen.
func (e *Engine) Clear() {
	e.mu.Lock()
	e.st.Entries = nil
	e.mu.Unlock()
	e.publish(EvCleared, nil)
}

// Running meldet, ob eine Sitzung läuft (auch während Wiederverbindung).
func (e *Engine) Running() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.st.Running
}

// Start beendet eine laufende Sitzung und beginnt eine neue mit c (asynchron).
func (e *Engine) Start(c Config) {
	e.Stop(proto.StopBenutzer)
	e.spMu.Lock()
	if err := e.SetConfig(c); err != nil {
		log.Printf("Konfiguration nicht gespeichert: %v", err)
	}
	c = e.Config()
	e.setSessionSpeech(c.Speech)
	e.setWantedLang(c.TargetLang)
	e.spMu.Unlock()
	ctx, cancel := context.WithCancelCause(context.Background())
	done := make(chan struct{})
	e.mu.Lock()
	e.st.Running = true
	e.cancel, e.done = cancel, done
	e.mu.Unlock()
	e.publish(EvRunning, true)
	go func() {
		defer close(done)
		e.loop(ctx, c)
		e.mu.Lock()
		e.st.Running, e.st.Speaking, e.st.Level = false, false, -90
		e.mu.Unlock()
		e.publish(EvRunning, false)
	}()
}

// stopCause trägt den Grund des Stopps bis zum Stop-Signal an den Server.
type stopCause struct{ reason string }

func (c stopCause) Error() string { return "gestoppt: " + c.reason }

// Stop beendet die laufende Sitzung; reason geht im Stop-Signal an den Server (proto.Stop*).
// Kehrt zurück, wenn die restlichen Übersetzungen abgeholt sind (höchstens etwa 10 s).
func (e *Engine) Stop(reason string) {
	e.mu.Lock()
	cancel, done := e.cancel, e.done
	e.cancel, e.done = nil, nil
	e.mu.Unlock()
	if cancel != nil {
		cancel(stopCause{reason})
		<-done
		e.setStatus("gestoppt", "")
	}
}

// loop hält die Verbindung (mit Wiederverbindung) und die Audioquelle am Laufen.
func (e *Engine) loop(ctx context.Context, c Config) {
	if c.Server == "" {
		e.setStatus("fehler", NoServer)
		return
	}
	audioCh := make(chan []byte, 256)
	src, cp, err := e.startCapture(c, audioCh)
	if err != nil {
		e.setStatus("fehler", err.Error())
		return
	}
	e.setCapture(cp)
	defer func() {
		src.Stop() // danach meldet die Quelle nichts mehr
		e.setCapture(nil)
		e.captureReport(nil)
	}()
	source := e.sourceName(c.Device)
	if cp.excludeOwn {
		source = "alle Ausgabegeräte ohne eigene Sprachausgabe"
	}

	tr, err := openTranscript(c.Transcript, e.opt.Dir, TranscriptHeader{
		Client: e.opt.Name, Version: e.opt.Version, Server: c.Server, Source: source, Start: time.Now()})
	if err != nil {
		e.setNotice(joinNotice(err.Error()+" – Übersetzung läuft ohne Mitschrift", cp.note))
	} else {
		e.setNotice(cp.note)
	}
	e.mu.Lock()
	e.tr = tr
	if tr != nil {
		e.st.TranscriptFiles = append([]string(nil), tr.paths...)
	}
	files := e.st.TranscriptFiles
	e.mu.Unlock()
	if tr != nil {
		e.publish(EvTranscript, files)
	}
	defer func() {
		e.mu.Lock()
		e.tr = nil
		e.mu.Unlock()
		tr.close()
	}()

	minBackoff := min(e.opt.MinBackoff, e.opt.MaxBackoff)
	backoff := minBackoff
	for ctx.Err() == nil {
		e.setStatus("verbinde", c.Server)
		var ready time.Time
		retry, err := e.session(ctx, c, audioCh, &ready)
		if ctx.Err() != nil {
			return
		}
		if !retry {
			e.setStatus("fehler", err.Error())
			return
		}
		if !ready.IsZero() && time.Since(ready) >= e.opt.MaxBackoff { // Sitzung war stabil: wieder von vorn
			backoff = minBackoff
		}
		e.setStatus("getrennt", fmt.Sprintf("%v – neuer Versuch in %s", err, backoff))
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, e.opt.MaxBackoff)
	}
}

// session führt eine Verbindung; retry=false bei Fehlern, die ein neuer Versuch nicht behebt.
// ready bekommt den Zeitpunkt, ab dem die Sitzung stand (bleibt leer, wenn der Server sie nicht angenommen hat).
func (e *Engine) session(ctx context.Context, c Config, audioCh <-chan []byte, ready *time.Time) (retry bool, err error) {
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	conn, _, err := websocket.Dial(dctx, c.Server, nil)
	cancel()
	if err != nil {
		return true, fmt.Errorf("Server nicht erreichbar: %w", err)
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1 << 20)
	c.Speech = e.sessionSpeech() // während der Sitzung geänderte Sprachausgabe gilt auch nach einer Wiederverbindung
	want := e.wantSpeech(c)
	hello0 := proto.Msg{Type: proto.TypeHello, Client: e.opt.Name, Version: proto.Version, SampleRate: proto.SampleRate, TargetLang: e.wantedLang(),
		WantOriginal: c.Transcript.Enabled && c.Transcript.Original,
		Speech:       &proto.Speech{Enabled: want, Voice: c.Speech.Voice, SampleRate: proto.SampleRate}}
	if err := wsjson.Write(ctx, conn, hello0); err != nil {
		return true, err
	}
	var hello proto.Msg
	hctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	err = wsjson.Read(hctx, conn, &hello)
	cancel()
	if err != nil {
		return true, fmt.Errorf("keine Antwort vom Server: %w", err)
	}
	switch hello.Type {
	case proto.TypeReady:
	case proto.TypeBusy:
		return true, fmt.Errorf("Server belegt: %s", hello.Message)
	default:
		return false, fmt.Errorf("Server: %s", hello.Message)
	}
	*ready = time.Now()
	e.setStatus("läuft", "verbunden, Sitzung "+hello.Session)
	e.transcriptErr(e.transcriptOf().connected(hello.Session, time.Now()))
	e.connBegin(ctx, c, conn, hello0, hello)
	defer e.connFinish()
	for drained := false; !drained; { // Audio aus der Zeit ohne Verbindung verwerfen
		select {
		case <-audioCh:
		default:
			drained = true
		}
	}

	// Empfang bewusst nicht an ctx gebunden: coder/websocket schließt die Verbindung, sobald der
	// Kontext eines laufenden Read endet – das Stop-Signal käme dann nie beim Server an.
	sctx, scancel := context.WithCancel(context.Background())
	defer scancel()
	rerr := make(chan error, 1)
	go func() { rerr <- e.receive(sctx, conn) }()
	go e.watchPlaying(sctx)

	// Senden: auf 100-ms-Pakete bündeln, Pegel an die Oberfläche
	const chunk = proto.SampleRate / 10 * 2
	var buf []byte
	lastLevel := time.Now()
	for {
		select {
		case <-ctx.Done():
			reason := proto.StopBenutzer
			var sc stopCause
			if errors.As(context.Cause(ctx), &sc) {
				reason = sc.reason
			}
			wctx, wc := context.WithTimeout(context.Background(), 2*time.Second)
			_ = wsjson.Write(wctx, conn, proto.Msg{Type: proto.TypeStop, Reason: reason})
			wc()
			select { // restliche Übersetzungen noch abholen
			case <-rerr:
			case <-time.After(8 * time.Second):
			}
			conn.Close(websocket.StatusNormalClosure, "")
			return false, ctx.Err()
		case err := <-rerr:
			return true, fmt.Errorf("Verbindung verloren: %w", err)
		case b := <-audioCh:
			buf = append(buf, b...)
			for len(buf) >= chunk {
				if ctx.Err() != nil {
					break // gestoppt: oben sauber mit Stop-Signal beenden
				}
				// Eigener Kontext: coder/websocket schließt die Verbindung, wenn der Kontext eines laufenden
				// Write endet – ein Stopp mitten im Senden ließe sonst das Stop-Signal nicht mehr durch.
				wctx, wc := context.WithTimeout(context.Background(), 5*time.Second)
				err := conn.Write(wctx, websocket.MessageBinary, buf[:chunk])
				wc()
				if err != nil {
					if ctx.Err() != nil {
						break // Stop während des Sendens: oben sauber beenden
					}
					return true, fmt.Errorf("Senden: %w", err)
				}
				if time.Since(lastLevel) > 150*time.Millisecond {
					l := audio.Level(buf[:chunk])
					e.mu.Lock()
					e.st.Level = l
					e.mu.Unlock()
					e.publish(EvLevel, l)
					lastLevel = time.Now()
				}
				buf = buf[chunk:]
			}
		}
	}
}

func (e *Engine) receive(ctx context.Context, conn *websocket.Conn) error {
	speechSeq := 0 // Satz, zu dem das folgende Audio gehört
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		if typ == websocket.MessageBinary {
			e.speechAudio(speechSeq, data)
			continue
		}
		var m proto.Msg
		if err := json.Unmarshal(data, &m); err != nil {
			log.Printf("unlesbare Nachricht vom Server: %v", err)
			continue
		}
		switch m.Type {
		case proto.TypeSpeechStart:
			speechSeq = m.Seq
			e.speechStart(m.Seq)
		case proto.TypeSpeechEnd:
			e.speechEnd(m)
		case proto.TypeTranslation:
			now := time.Now()
			if m.TargetLang == "" {
				m.TargetLang = proto.DefaultLang // Server ohne wählbare Zielsprache
			}
			en := Entry{Seq: m.Seq, Time: now.Format("15:04:05"), Text: m.Text, Lang: m.TargetLang, Original: m.Original, LatencyMs: m.LatencyMs, AudioMs: m.AudioMs}
			e.transcriptErr(e.transcriptOf().add(en, now))
			e.mu.Lock()
			e.st.Entries = append(e.st.Entries, en)
			if len(e.st.Entries) > MaxEntries {
				e.st.Entries = e.st.Entries[len(e.st.Entries)-MaxEntries:]
			}
			e.mu.Unlock()
			e.publish(EvTranslation, en)
		case proto.TypeActivity:
			if m.Speaking != nil {
				e.mu.Lock()
				e.st.Speaking = *m.Speaking
				e.mu.Unlock()
				e.publish(EvSpeaking, *m.Speaking)
			}
		case proto.TypeTargetLang:
			e.targetConfirmed(m)
		case proto.TypeError:
			e.setStatus("läuft", "Hinweis vom Server: "+m.Message)
		}
	}
}

func (e *Engine) transcriptOf() *transcript {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.tr
}

func (e *Engine) transcriptErr(err error) {
	if err != nil {
		e.setNotice(err.Error())
	}
}

// sourceName liefert den Anzeigenamen der Quelle (für die Kopfzeile der Mitschrift).
func (e *Engine) sourceName(id string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, d := range e.st.Devices {
		if d.ID == id {
			return d.Name
		}
	}
	if id == "" {
		return "Standardgerät"
	}
	return id
}

// OpenTranscriptDir öffnet den Ordner der Mitschriften (legt ihn bei Bedarf an).
func (e *Engine) OpenTranscriptDir() error {
	dir := e.State().TranscriptDir
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return OpenDir(dir)
}

// AcquireInstance belegt die Instanzsperre beider Varianten (ein lokaler Port), damit nicht zwei
// Clients gleichzeitig mitschneiden. Die Sperre gilt, bis release aufgerufen wird oder der Prozess endet.
func AcquireInstance(addr string) (release func(), err error) {
	if addr == "" {
		addr = InstanceAddr
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("es läuft bereits ein Dolmetscher-Client (%s belegt)", addr)
	}
	go func() { // Verbindungen sofort schließen, der Port dient nur als Sperre
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	return func() { ln.Close() }, nil
}

// InstanceAddr ist der Port der Instanzsperre.
const InstanceAddr = "127.0.0.1:8764"
