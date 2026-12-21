package main

import (
	"testing"

	"dolmetscher/internal/audio"
	"dolmetscher/internal/clientcore"
)

func TestClampFont(t *testing.T) {
	for _, c := range []struct{ in, want float32 }{{0, defaultFont}, {-3, defaultFont}, {5, minFont}, {30, 30}, {500, maxFont}} {
		if got := clampFont(c.in); got != c.want {
			t.Errorf("clampFont(%v) = %v, erwartet %v", c.in, got, c.want)
		}
	}
}

func TestFitFont(t *testing.T) {
	if got := fitFont(600); got != 30 {
		t.Errorf("fitFont(600) = %v", got)
	}
	if got := fitFont(100); got != minFont {
		t.Errorf("schmales Fenster: %v", got)
	}
	if got := fitFont(5000); got != maxFont {
		t.Errorf("breites Fenster: %v", got)
	}
}

func TestStatusColorDistinct(t *testing.T) {
	seen := map[[4]uint8]string{}
	for _, s := range []string{"läuft", "verbinde", "fehler", "gestoppt"} {
		c := statusColor(s)
		k := [4]uint8{c.R, c.G, c.B, c.A}
		if c.A != 0xff {
			t.Errorf("%s: nicht deckend", s)
		}
		if prev, ok := seen[k]; ok && !(s == "verbinde" && prev == "getrennt") {
			t.Errorf("%s hat dieselbe Farbe wie %s", s, prev)
		}
		seen[k] = s
	}
	if statusColor("verbinde") != statusColor("getrennt") {
		t.Error("verbinde und getrennt sollen gleich aussehen")
	}
}

func TestLevelFraction(t *testing.T) {
	for _, c := range []struct {
		db   float64
		want float32
	}{{-90, 0}, {-60, 0}, {-30, 0.5}, {0, 1}, {6, 1}} {
		if got := levelFraction(c.db); got != c.want {
			t.Errorf("levelFraction(%v) = %v, erwartet %v", c.db, got, c.want)
		}
	}
}

func TestShorten(t *testing.T) {
	if got := shorten("  kurz  ", 10); got != "kurz" {
		t.Errorf("%q", got)
	}
	if got := shorten("Übersetzung läuft", 5); got != "Über…" {
		t.Errorf("%q", got)
	}
}

func TestSelectedDevice(t *testing.T) {
	devs := []audio.Device{{ID: "a", Name: "A"}, {ID: "b", Name: "B", Default: true}}
	st := clientcore.State{Devices: devs}
	if got := selectedDevice(st); got != "b" {
		t.Errorf("Standard erwartet, bekam %q", got)
	}
	st.Config.Device = "a"
	if got := selectedDevice(st); got != "a" {
		t.Errorf("gespeichertes Gerät erwartet, bekam %q", got)
	}
	st.Config.Device = "weg"
	st.Devices = []audio.Device{{ID: "x"}}
	if got := selectedDevice(st); got != "x" {
		t.Errorf("erstes Gerät erwartet, bekam %q", got)
	}
	if got := selectedDevice(clientcore.State{}); got != "" {
		t.Errorf("leer erwartet, bekam %q", got)
	}
}
