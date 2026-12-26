package clientcore

import (
	"os"
	"time"

	"dolmetscher/internal/audio"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigDefaultsAndRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if c := LoadConfig(dir); c.Server != DefaultServer {
		t.Errorf("Vorgabe Server = %q", c.Server)
	}
	want := Config{Server: "ws://x:1/ws", Device: "dev1", TargetLang: "en"}
	if err := SaveConfig(dir, want); err != nil {
		t.Fatal(err)
	}
	if got := LoadConfig(dir); got != want {
		t.Errorf("geladen %+v, erwartet %+v", got, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.json.neu")); !os.IsNotExist(err) {
		t.Error("temporäre Datei blieb liegen")
	}
}

func TestConfigOldFileAndEmptyServer(t *testing.T) {
	dir := t.TempDir()
	// Datei eines Clients bis 0.1.3 (nur server/device) und leerer Server
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"server":"","device":"d"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c := LoadConfig(dir)
	if c.Server != DefaultServer || c.Device != "d" || c.TargetLang != "de" {
		t.Errorf("geladen %+v", c)
	}
	e := New(Options{Dir: dir, CaptureDevices: noDevices})
	if err := e.SetConfig(Config{}); err != nil {
		t.Fatal(err)
	}
	if e.Config().Server != DefaultServer {
		t.Error("leerer Server nicht ersetzt")
	}
}

func TestDefaultDirAndLog(t *testing.T) {
	if !strings.HasSuffix(DefaultDir(), "dolmetscher") {
		t.Errorf("DefaultDir = %q", DefaultDir())
	}
	dir := t.TempDir()
	SetupLog(dir)
	if _, err := os.Stat(filepath.Join(dir, "client.log")); err != nil {
		t.Error(err)
	}
	if hostname() == "" {
		t.Error("hostname leer")
	}
}

func TestStartWithoutServer(t *testing.T) {
	old := DefaultServer
	DefaultServer = ""
	t.Cleanup(func() { DefaultServer = old })
	e := New(Options{Dir: t.TempDir(), NewSource: func(string) audio.Source { t.Error("Quelle darf ohne Server nicht starten"); return nil }})
	e.Start(Config{})
	deadline := time.Now().Add(2 * time.Second)
	for e.Running() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if st := e.State(); st.Status != "fehler" || st.Detail != NoServer {
		t.Errorf("Status ohne Server: %q %q", st.Status, st.Detail)
	}
}
