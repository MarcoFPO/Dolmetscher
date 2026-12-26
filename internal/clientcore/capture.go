package clientcore

// Wahl der Aufnahme: normaler Mitschnitt eines Geräts oder (experimentell, nur Windows) alles außer der
// eigenen Sprachausgabe. Die Rückkopplungssperre richtet sich nach der laufenden Aufnahme.

import (
	"log"
	"strings"

	"dolmetscher/internal/audio"
)

// Hinweise, wenn die Aufnahme ohne eigene Sprachausgabe gewählt ist, aber nicht läuft.
const (
	ExcludeOwnDeviceNotice = "„Eigene Sprachausgabe nicht aufnehmen“ geht nur mit dem Standardgerät als Quelle – " +
		"normale Aufnahme des gewählten Geräts."
	// CaptureLostNotice erscheint, solange diese Aufnahme unterbrochen ist.
	CaptureLostNotice = "Aufnahme unterbrochen – es wird gerade nichts übersetzt. Der Client versucht, sie neu zu öffnen."

	ExcludeOwnFailedNotice = "„Eigene Sprachausgabe nicht aufnehmen“ geht auf diesem Windows nicht – normale Aufnahme."
)

// capture beschreibt die laufende Aufnahme.
type capture struct {
	device     string // mitgeschnittenes Gerät, leer = Standardgerät
	excludeOwn bool   // eigene Sprachausgabe ist nicht enthalten
	note       string // Hinweis für den Nutzer
}

// startCapture öffnet die Aufnahme nach c. Die Aufnahme ohne eigene Sprachausgabe erfasst alle Ausgabegeräte;
// sie ersetzt deshalb nur das Standardgerät, nie ein ausdrücklich gewähltes anderes.
func (e *Engine) startCapture(c Config, out chan<- []byte) (audio.Source, *capture, error) {
	cp := &capture{device: c.Device}
	if c.ExcludeOwn && e.State().ExcludeOwnAvailable {
		if e.isDefaultSource(c.Device) {
			src := e.opt.NewOwnExcluded(e.captureReport)
			err := src.Start(out)
			if err == nil {
				log.Print("Aufnahme: alle Ausgabegeräte ohne eigene Sprachausgabe")
				cp.excludeOwn = true
				return src, cp, nil
			}
			log.Printf("Aufnahme ohne eigene Sprachausgabe: %v", err)
			cp.note = ExcludeOwnFailedNotice
		} else {
			cp.note = ExcludeOwnDeviceNotice
		}
	}
	src := e.opt.NewSource(c.Device)
	if err := src.Start(out); err != nil {
		return nil, nil, err
	}
	return src, cp, nil
}

// isDefaultSource: Ist id das aktuelle Standardgerät? Neu eingelesen, weil es seit dem Programmstart gewechselt haben kann.
func (e *Engine) isDefaultSource(id string) bool {
	if id == "" {
		return true
	}
	devs, err := e.opt.CaptureDevices()
	if err != nil {
		log.Printf("Quellen: %v", err)
	}
	for _, d := range devs {
		if d.ID == id {
			return d.Default
		}
	}
	return false
}

// captureReport zeigt eine Unterbrechung der laufenden Aufnahme an (err) bzw. nimmt den Hinweis zurück (nil).
func (e *Engine) captureReport(err error) {
	msg := ""
	if err != nil {
		msg = CaptureLostNotice
	}
	e.updateNotice(func() { e.lost = msg })
}

func (e *Engine) setCapture(cp *capture) {
	e.mu.Lock()
	e.cap = cp
	e.mu.Unlock()
	e.setSpeech(func(s *SpeechState) { s.OwnExcluded = cp != nil && cp.excludeOwn })
}

// joinNotice verbindet zwei Hinweise; leere fallen weg.
func joinNotice(a, b string) string { return strings.TrimSpace(a + " " + b) }
