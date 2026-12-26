// Package clientcore ist der gemeinsame Kern beider Client-Varianten (Web-Client und Fenster-Client):
// Aufnahme, Sitzung mit dem Dolmetscher-Server (Wiederverbindung, Stop-Signal), Zustand, Ereignisse
// und Konfiguration. Er enthält keine Oberfläche.
package clientcore

import (
	"encoding/json"
	"os"
	"path/filepath"

	"dolmetscher/proto"
)

// DefaultServer ist die Vorgabe für neue Installationen. Im Quelltext leer; build.sh setzt sie aus
// deploy/local.env (DOLMETSCHER_SERVER) per -ldflags "-X dolmetscher/internal/clientcore.DefaultServer=…".
var DefaultServer = ""

// NoServer ist die Meldung, wenn weder Vorgabe noch gespeicherte Adresse vorhanden ist.
const NoServer = "Keine Server-Adresse – bitte eintragen (z. B. ws://server:8090/ws)"

// Config sind die gespeicherten Einstellungen (config.json), gemeinsam für beide Varianten.
type Config struct {
	Server     string           `json:"server"`
	Device     string           `json:"device"`
	Transcript TranscriptConfig `json:"transcript"`
	Window     WindowConfig     `json:"window"`
	Speech     SpeechConfig     `json:"speech"`
	TargetLang string           `json:"target_lang"` // Zielsprache, ISO 639-1

	ExcludeOwn bool `json:"exclude_own"` // experimentell, nur Windows: Aufnahme ohne die eigene Sprachausgabe
}

// WindowConfig gehört zum Fenster-Client (Variante B). Gio kennt keine Fensterposition, daher nur die Größe.
type WindowConfig struct {
	Width      float32 `json:"width,omitempty"`  // dp
	Height     float32 `json:"height,omitempty"` // dp
	FontSize   float32 `json:"font_size,omitempty"`
	FitWidth   bool    `json:"fit_width"`   // Schriftgröße folgt der Fensterbreite
	TopMost    bool    `json:"top_most"`    // immer im Vordergrund (nur Windows)
	HideHeader bool    `json:"hide_header"` // Kopfzeile ausblenden
}

// DefaultConfig liefert die Vorgaben.
func DefaultConfig() Config {
	return Config{Server: DefaultServer, Transcript: DefaultTranscriptConfig(), Speech: DefaultSpeechConfig(), TargetLang: proto.DefaultLang}
}

// DefaultDir ist der Konfigordner: %AppData%\dolmetscher bzw. ~/.config/dolmetscher.
func DefaultDir() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "dolmetscher")
}

// LoadConfig liest config.json aus dir; fehlende Felder behalten die Vorgaben.
func LoadConfig(dir string) Config {
	c := DefaultConfig()
	if b, err := os.ReadFile(filepath.Join(dir, "config.json")); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	if c.Server == "" {
		c.Server = DefaultServer
	}
	if c.TargetLang == "" {
		c.TargetLang = proto.DefaultLang
	}
	return c
}

// SaveConfig schreibt config.json nach dir (atomar über eine temporäre Datei).
func SaveConfig(dir string, c Config) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "config.json.neu")
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "config.json"))
}
