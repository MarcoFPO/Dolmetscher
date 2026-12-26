package clientcore

// Sprachausgabe im Client (Protokoll 3): der Server schickt zu jeder Übersetzung PCM16 24 kHz,
// der Client puffert es (audio.Player) und spielt es auf einem wählbaren Ausgabegerät ab.

import (
	"context"
	"log"
	"slices"
	"strings"
	"time"

	"dolmetscher/internal/audio"
	"dolmetscher/proto"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// Vorgaben der Wiedergabe (Konzept Abschnitt 6.4).
const (
	SpeechPrebuffer  = 200 * time.Millisecond // Jitter-Puffer
	SpeechMaxBacklog = 15 * time.Second       // darüber werden die ältesten noch nicht begonnenen Sätze übersprungen
)

// SpeechConfig sind die Einstellungen der Sprachausgabe.
type SpeechConfig struct {
	Enabled bool   `json:"enabled"`
	Device  string `json:"device"` // Ausgabegerät, leer = Standardgerät
	Volume  int    `json:"volume"` // 0…100
	Voice   string `json:"voice"`  // leer = Vorgabe des Servers
}

// DefaultSpeechConfig: aus, Lautstärke 80.
func DefaultSpeechConfig() SpeechConfig { return SpeechConfig{Volume: 80} }

// SpeechState ist der Zustand der Sprachausgabe für die Oberflächen.
type SpeechState struct {
	Available bool     `json:"available"`         // Server bietet Sprachausgabe an (erst nach Verbindung bekannt)
	Voices    []string `json:"voices"`            // Stimmen des Servers
	Default   string   `json:"default,omitempty"` // Vorgabe-Stimme des Servers
	Active    bool     `json:"active"`            // Ausgabe läuft gerade
	Blocked   string   `json:"blocked,omitempty"` // Grund, warum sie nicht läuft (z. B. Rückkopplung)
	Playing   int      `json:"playing,omitempty"` // seq des gesprochenen Satzes

	OwnExcluded bool `json:"own_excluded"` // laufende Aufnahme enthält die eigene Sprachausgabe nicht: keine Sperre nötig
}

// OutputDevices liefert die Ausgabegeräte (neu eingelesen).
func (e *Engine) OutputDevices() []audio.Device {
	devs, err := e.opt.PlaybackDevices()
	if err != nil {
		log.Printf("Ausgabegeräte: %v", err)
	}
	e.mu.Lock()
	e.st.OutputDevices = devs
	e.mu.Unlock()
	return devs
}

// feedbackReason prüft, ob die Ausgabe auf dem mitgeschnittenen Gerät landen würde ("" = in Ordnung).
func (e *Engine) feedbackReason(c Config) string {
	if e.opt.File != "" {
		return "" // Testdatei: nichts wird mitgeschnitten
	}
	e.mu.Lock()
	caps, outs, cp := e.st.Devices, e.st.OutputDevices, e.cap
	e.mu.Unlock()
	missing := OutputMissing(c.Speech.Device, outs)
	device, note := c.Device, ""
	if cp != nil { // maßgeblich ist die laufende Aufnahme, nicht die (evtl. schon geänderte) Einstellung
		device, note = cp.device, cp.note
	}
	if missing {
		return joinNotice(note, OutputMissingNotice)
	}
	if cp != nil && cp.excludeOwn {
		return ""
	}
	if audio.Feedback(device, c.Speech.Device, caps, outs) {
		return joinNotice(note, FeedbackNotice)
	}
	return ""
}

// FeedbackNotice ist der Hinweis bei gesperrter Sprachausgabe (Rückkopplung).
const FeedbackNotice = "Ausgabegerät ist das mitgeschnittene Gerät (oder nicht eindeutig) – die Sprachausgabe würde wieder " +
	"erkannt und übersetzt. Bitte ein anderes Ausgabegerät wählen, z. B. Kopfhörer."

// OutputMissingNotice ist der Hinweis, wenn das gewählte Ausgabegerät nicht (mehr) da ist.
const OutputMissingNotice = "Das gewählte Ausgabegerät ist nicht vorhanden. Bitte anschließen und neu einlesen (↻) " +
	"oder ein anderes wählen."

// OutputMissing: Ist das ausdrücklich gewählte Ausgabegerät id nicht in der Liste? Leer (Standardgerät) fehlt nie.
func OutputMissing(id string, outs []audio.Device) bool {
	return id != "" && !slices.ContainsFunc(outs, func(d audio.Device) bool { return d.ID == id })
}

// wantSpeech: soll in dieser Sitzung gesprochen werden? Setzt bei Sperre den Grund.
func (e *Engine) wantSpeech(c Config) bool {
	reason := ""
	if c.Speech.Enabled {
		reason = e.feedbackReason(c)
	}
	e.setSpeech(func(s *SpeechState) { s.Blocked = reason })
	if reason != "" {
		e.setNotice(reason)
		return false
	}
	e.mu.Lock()
	n, ok := strings.CutSuffix(e.notice, FeedbackNotice)
	if !ok {
		n, ok = strings.CutSuffix(e.notice, OutputMissingNotice)
	}
	e.mu.Unlock()
	if ok {
		e.setNotice(strings.TrimSpace(n)) // Sperre aufgehoben
	}
	return c.Speech.Enabled
}

func (e *Engine) setSpeech(f func(*SpeechState)) {
	e.mu.Lock()
	f(&e.st.Speech)
	s := e.st.Speech
	s.Voices = append([]string(nil), s.Voices...)
	e.mu.Unlock()
	e.publish(EvSpeech, s)
}

func (e *Engine) sessionSpeech() SpeechConfig {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.speech
}

func (e *Engine) setSessionSpeech(sc SpeechConfig) {
	e.mu.Lock()
	e.speech = sc
	e.mu.Unlock()
}

// connBegin übernimmt eine neue Verbindung: sent ist das hello, ready die Antwort des Servers.
func (e *Engine) connBegin(ctx context.Context, c Config, conn *websocket.Conn, sent, ready proto.Msg) {
	e.spMu.Lock()
	defer e.spMu.Unlock()
	e.targetBegin(ctx, conn, sent.TargetLang, ready)
	e.speechBegin(ctx, c, conn, sent.Speech, ready.Speech)
	e.mu.Lock()
	e.conn = conn
	e.mu.Unlock()
}

// connFinish räumt am Ende einer Verbindung auf und schließt die Sprachausgabe.
func (e *Engine) connFinish() {
	e.spMu.Lock()
	defer e.spMu.Unlock()
	e.mu.Lock()
	e.conn = nil
	e.mu.Unlock()
	e.stopOutput()
	e.targetFinish()
}

// speechBegin startet die Sprachausgabe einer neuen Verbindung. sent ist die Anforderung aus dem hello, info die
// Antwort des Servers. Hat SetSpeech seit dem hello etwas geändert, gilt das Neue.
// Nur mit gesperrtem spMu aufrufen.
func (e *Engine) speechBegin(ctx context.Context, c Config, conn *websocket.Conn, sent, info *proto.Speech) {
	c.Speech = e.sessionSpeech()
	on := e.speechReady(c, e.wantSpeech(c), info)
	if info != nil && info.Available && (on != sent.Enabled || on && c.Speech.Voice != sent.Voice) {
		// geändert, oder die Ausgabe ließ sich nicht öffnen: Server soll nicht umsonst sprechen
		wctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		_ = wsjson.Write(wctx, conn, proto.Msg{Type: proto.TypeSpeech,
			Speech: &proto.Speech{Enabled: on, Voice: c.Speech.Voice, SampleRate: proto.SampleRate}})
		cancel()
	}
	e.setSpeechOn(on)
}

// startOutput öffnet das Ausgabegerät (falls nicht schon offen); ein anderes offenes wird vorher geschlossen.
// Wie stopOutput nur mit gesperrtem spMu aufrufen.
func (e *Engine) startOutput(c Config) error {
	e.mu.Lock()
	if e.out != nil && e.outDev == c.Speech.Device {
		e.mu.Unlock()
		return nil
	}
	e.mu.Unlock()
	e.stopOutput()
	p := audio.NewPlayer(SpeechPrebuffer, SpeechMaxBacklog)
	p.SetVolume(c.Speech.Volume)
	o := e.opt.NewOutput(c.Speech.Device)
	if err := o.Start(p.Fill); err != nil {
		return err
	}
	e.mu.Lock()
	e.out, e.outDev, e.player = o, c.Speech.Device, p
	e.mu.Unlock()
	e.setSpeech(func(s *SpeechState) { s.Active = true })
	return nil
}

// stopOutput schließt das Ausgabegerät und verwirft ungespieltes Audio.
func (e *Engine) stopOutput() {
	e.mu.Lock()
	o := e.out
	e.out, e.player = nil, nil
	e.mu.Unlock()
	if o == nil {
		return
	}
	o.Stop()
	e.setSpeech(func(s *SpeechState) { s.Active, s.Playing = false, 0 })
}

func (e *Engine) playerOf() *audio.Player {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.player
}

// speechReady verarbeitet ready.speech und startet bei Bedarf die Ausgabe. Liefert, ob gesprochen wird.
func (e *Engine) speechReady(c Config, want bool, info *proto.Speech) bool {
	e.setSpeech(func(s *SpeechState) {
		s.Available = info != nil && info.Available
		s.Voices, s.Default = nil, ""
		if info != nil {
			s.Voices, s.Default = info.Voices, info.Default
		}
	})
	if !want {
		return false
	}
	if info == nil || !info.Available {
		e.setNotice("Der Server bietet gerade keine Sprachausgabe an – nur Text.")
		return false
	}
	if err := e.startOutput(c); err != nil {
		e.setNotice("Sprachausgabe: " + err.Error())
		return false
	}
	return true
}

// SetSpeech übernimmt neue Einstellungen der Sprachausgabe sofort, auch während einer Sitzung.
func (e *Engine) SetSpeech(sc SpeechConfig) error {
	e.spMu.Lock()
	defer e.spMu.Unlock()
	c := e.Config()
	c.Speech = sc
	err := e.SetConfig(c)
	e.setSessionSpeech(sc)

	if p := e.playerOf(); p != nil {
		p.SetVolume(sc.Volume)
	}
	e.mu.Lock()
	conn := e.conn
	e.mu.Unlock()
	if conn == nil {
		e.wantSpeech(c) // nur Sperrgrund anzeigen
		return err
	}
	on := e.wantSpeech(c)
	e.mu.Lock()
	available := e.st.Speech.Available
	e.mu.Unlock()
	if on && available {
		if serr := e.startOutput(c); serr != nil {
			e.setNotice("Sprachausgabe: " + serr.Error())
			on = false
		}
	}
	if !on || !available {
		e.stopOutput()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if werr := wsjson.Write(ctx, conn, proto.Msg{Type: proto.TypeSpeech,
		Speech: &proto.Speech{Enabled: on && available, Voice: sc.Voice, SampleRate: proto.SampleRate}}); werr != nil {
		log.Printf("Sprachausgabe umschalten: %v", werr)
	}
	e.setSpeechOn(on && available)
	return err
}

// speechMsg verarbeitet speech_start / speech_end und Audio des Servers.
func (e *Engine) speechStart(seq int) {
	if p := e.playerOf(); p != nil {
		e.markSkipped(p.Begin(seq))
	}
}

func (e *Engine) speechAudio(seq int, pcm []byte) {
	if p := e.playerOf(); p != nil {
		e.markSkipped(p.Write(seq, pcm))
	}
}

func (e *Engine) speechEnd(m proto.Msg) {
	if p := e.playerOf(); p != nil {
		p.End(m.Seq)
	}
	if m.Skipped {
		e.markSkipped([]int{m.Seq})
	}
	if m.Message != "" {
		e.setNotice(m.Message)
	}
}

// markSkipped kennzeichnet Sätze, die nicht (vollständig) gesprochen wurden.
func (e *Engine) markSkipped(seqs []int) {
	for _, seq := range seqs {
		e.mu.Lock()
		for i := len(e.st.Entries) - 1; i >= 0; i-- {
			if e.st.Entries[i].Seq == seq {
				e.st.Entries[i].SpeechSkipped = true
				break
			}
		}
		e.mu.Unlock()
		e.publish(EvSpeechSkipped, seq)
	}
}

// watchPlaying meldet den gerade gesprochenen Satz an die Oberflächen, solange ctx läuft.
func (e *Engine) watchPlaying(ctx context.Context) {
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	last := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		cur := 0
		if p := e.playerOf(); p != nil {
			cur = p.Playing()
		}
		if cur != last {
			last = cur
			e.setSpeech(func(s *SpeechState) { s.Playing = cur })
		}
	}
}
