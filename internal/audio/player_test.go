package audio

import (
	"encoding/binary"
	"encoding/hex"
	"runtime"
	"slices"
	"testing"
	"time"
)

// pcm liefert ms Millisekunden Audio mit konstantem Wert v.
func pcm(ms int, v int16) []byte {
	b := make([]byte, ms*bytesPerMs)
	for i := 0; i < len(b); i += 2 {
		binary.LittleEndian.PutUint16(b[i:], uint16(v))
	}
	return b
}

func sample(b []byte, i int) int16 { return int16(binary.LittleEndian.Uint16(b[2*i:])) }

func TestPlayerJitterBuffer(t *testing.T) {
	p := NewPlayer(200*time.Millisecond, 15*time.Second)
	out := make([]byte, 20*bytesPerMs)
	p.Begin(1)
	p.Write(1, pcm(100, 1000))
	p.Fill(out)
	if sample(out, 0) != 0 || p.Playing() != 0 {
		t.Fatal("vor 200 ms Puffer darf nichts spielen")
	}
	p.Write(1, pcm(100, 1000))
	p.Fill(out)
	if sample(out, 0) != 1000 || p.Playing() != 1 {
		t.Fatalf("nach 200 ms Puffer soll es spielen: %d", sample(out, 0))
	}
	if q := p.Queued(); q != 180*time.Millisecond {
		t.Errorf("Rest %v", q)
	}
}

func TestPlayerShortSentenceAndUnderrun(t *testing.T) {
	p := NewPlayer(200*time.Millisecond, 15*time.Second)
	out := make([]byte, 30*bytesPerMs)
	p.Begin(1)
	p.Write(1, pcm(50, 7))
	p.End(1) // kurzer, vollständiger Satz: sofort spielen
	p.Begin(2)
	p.Write(2, pcm(10, 9))
	p.Fill(out)
	if sample(out, 0) != 7 {
		t.Fatal("vollständiger kurzer Satz spielt nicht")
	}
	p.Fill(out) // 20 ms Rest von Satz 1, dann Satz 2 im Puffer (10 ms < 200 ms): Stille
	if sample(out, 0) != 7 || sample(out, 20*bytesPerMs/2) != 0 {
		t.Errorf("Übergang: %d %d", sample(out, 0), sample(out, 20*bytesPerMs/2))
	}
	if p.Playing() != 0 {
		t.Errorf("Satz 2 darf noch nicht laufen: %d", p.Playing())
	}
	// Unterlauf mitten im Satz: neu puffern
	p.Write(2, pcm(200, 9))
	p.Fill(out)
	if sample(out, 0) != 9 || p.Playing() != 2 {
		t.Fatal("Satz 2 spielt nicht")
	}
	big := make([]byte, 300*bytesPerMs)
	p.Fill(big) // leert den Puffer, Satz noch offen
	p.Write(2, pcm(50, 9))
	p.Fill(out)
	if sample(out, 0) != 0 {
		t.Error("nach Unterlauf soll erst wieder gepuffert werden")
	}
	p.End(2)
	p.Fill(out)
	if sample(out, 0) != 9 {
		t.Error("Satzende soll den Rest sofort spielen")
	}
}

func TestPlayerBacklogSkipsOldestUnstarted(t *testing.T) {
	p := NewPlayer(0, 1*time.Second)
	out := make([]byte, 10*bytesPerMs)
	p.Begin(1)
	p.Write(1, pcm(600, 1))
	p.End(1)
	p.Fill(out) // Satz 1 läuft
	p.Begin(2)
	p.Write(2, pcm(300, 2))
	p.End(2)
	p.Begin(3)
	skipped := p.Write(3, pcm(300, 3)) // 590+300+300 ms > 1 s: Satz 2 fällt weg, der laufende bleibt
	if !slices.Equal(skipped, []int{2}) {
		t.Fatalf("übersprungen: %v", skipped)
	}
	if p.Write(2, pcm(10, 2)) != nil || p.Queued() != 890*time.Millisecond {
		t.Errorf("verworfener Satz nimmt Audio an oder Rest falsch: %v", p.Queued())
	}
	p.Clear()
	if p.Queued() != 0 || p.Playing() != 0 {
		t.Error("Clear")
	}
}

func TestPlayerVolume(t *testing.T) {
	p := NewPlayer(0, 0)
	out := make([]byte, 10*bytesPerMs)
	p.SetVolume(50)
	p.Begin(1)
	p.Write(1, pcm(10, 1000))
	p.Fill(out)
	if s := sample(out, 0); s != 250 {
		t.Errorf("50 %% → Faktor 0,25: %d", s)
	}
	p.SetVolume(-5)
	p.Write(1, pcm(10, -1000))
	p.Fill(out)
	if s := sample(out, 0); s != 0 {
		t.Errorf("stumm: %d", s)
	}
	p.SetVolume(200)
	p.Write(1, pcm(10, -1000))
	p.Fill(out)
	if s := sample(out, 0); s != -1000 {
		t.Errorf("voll: %d", s)
	}
}

func TestPlayerFreesPlayedAudio(t *testing.T) {
	p := NewPlayer(0, 0)
	p.Begin(1)
	p.Write(1, pcm(5000, 1))
	out := make([]byte, 4000*bytesPerMs)
	p.Fill(out)
	p.mu.Lock()
	n := len(p.queue[0].data)
	p.mu.Unlock()
	if n != 1000*bytesPerMs {
		t.Errorf("gespieltes Audio nicht freigegeben: %d", n)
	}
}

func id(s string) string { return hex.EncodeToString([]byte(s)) }

func TestFeedback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Linux-Regeln")
	}
	caps := []Device{
		{ID: id("alsa_output.pci.analog-stereo.monitor"), Name: "Monitor of Eingebaute Audio", Default: true},
		{ID: id("alsa_input.pci.analog-stereo"), Name: "Mikrofon"},
		{ID: id("bluez_output.kopfhoerer.monitor"), Name: "Monitor of Kopfhörer"},
	}
	outs := []Device{
		{ID: id("alsa_output.pci.analog-stereo"), Name: "Eingebaute Audio", Default: true},
		{ID: id("bluez_output.kopfhoerer"), Name: "Kopfhörer"},
	}
	cases := []struct {
		cap, out string
		want     bool
	}{
		{caps[0].ID, outs[0].ID, true},  // gleiches Gerät
		{caps[0].ID, "", true},          // Standard-Ausgabe = mitgeschnittenes Gerät
		{"", "", true},                  // beide Standard
		{caps[0].ID, outs[1].ID, false}, // Kopfhörer
		{caps[2].ID, outs[0].ID, false},
		{caps[1].ID, outs[0].ID, false}, // Mikrofon
		{caps[0].ID, "unbekannt", true}, // nicht bestimmbar: sicherheitshalber sperren
		{"weg", outs[1].ID, true},
	}
	for _, c := range cases {
		if got := Feedback(c.cap, c.out, caps, outs); got != c.want {
			t.Errorf("Feedback(%s, %s) = %v", decodeID(c.cap), decodeID(c.out), got)
		}
	}
	// Erkennung nur über den Namen (IDs ohne Pulse-Namen)
	if !monitorOf(Device{ID: "zz", Name: "Monitor of X"}, Device{ID: "yy", Name: "X"}) {
		t.Error("Name")
	}
	if decodeID("nicht-hex") != "" {
		t.Error("decodeID")
	}
}
