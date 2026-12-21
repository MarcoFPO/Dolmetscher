package audio

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func sine(n, rate int) []byte {
	b := make([]byte, 2*n)
	for i := 0; i < n; i++ {
		binary.LittleEndian.PutUint16(b[2*i:], uint16(int16(8000*math.Sin(2*math.Pi*440*float64(i)/float64(rate)))))
	}
	return b
}

func TestDecodeWAVResample(t *testing.T) {
	in := EncodeWAV(sine(48000, 48000), 48000) // 1 s bei 48 kHz
	out, err := DecodeWAV24k(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2*24000 {
		t.Errorf("Länge %d, erwartet %d", len(out), 2*24000)
	}
	if l := Level(out); l < -16 || l > -14.5 { // Sinus mit 8000/32768 ≈ -15,3 dBFS RMS
		t.Errorf("Pegel %.1f dBFS", l)
	}
}

func TestDecodeWAVFloatStereo(t *testing.T) {
	const n = 2400
	data := make([]byte, n*8)
	for i := 0; i < n; i++ {
		binary.LittleEndian.PutUint32(data[8*i:], math.Float32bits(0.5))
		binary.LittleEndian.PutUint32(data[8*i+4:], math.Float32bits(-0.5))
	}
	wav := make([]byte, 44+len(data))
	copy(wav, "RIFF")
	copy(wav[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(wav[16:], 16)
	binary.LittleEndian.PutUint16(wav[20:], 3)
	binary.LittleEndian.PutUint16(wav[22:], 2)
	binary.LittleEndian.PutUint32(wav[24:], 24000)
	binary.LittleEndian.PutUint16(wav[34:], 32)
	copy(wav[36:], "data")
	binary.LittleEndian.PutUint32(wav[40:], uint32(len(data)))
	copy(wav[44:], data)
	out, err := DecodeWAV24k(wav)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2*n || Level(out) > -80 { // Kanäle heben sich auf
		t.Errorf("len=%d Pegel=%.1f", len(out), Level(out))
	}
}

func TestDecodeWAVErrors(t *testing.T) {
	cases := map[string][]byte{
		"kein RIFF":  []byte("hallo welt, keine wav"),
		"ohne Daten": []byte("RIFF\x04\x00\x00\x00WAVE"),
		"8 bit": func() []byte {
			b := EncodeWAV(make([]byte, 4), 8000)
			binary.LittleEndian.PutUint16(b[34:], 8)
			return b
		}(),
		"fmt zu kurz": append([]byte("RIFF\x00\x00\x00\x00WAVEfmt \x04\x00\x00\x00"), 1, 0, 1, 0),
	}
	for name, b := range cases {
		if _, err := DecodeWAV24k(b); err == nil {
			t.Errorf("%s: kein Fehler", name)
		}
	}
	if _, err := ReadWAV24k(filepath.Join(t.TempDir(), "fehlt.wav")); err == nil {
		t.Error("fehlende Datei: kein Fehler")
	}
}

func TestLevelSilence(t *testing.T) {
	if Level(nil) != -90 || Level(make([]byte, 100)) != -90 {
		t.Error("Stille muss -90 dBFS sein")
	}
}

func TestFileSource(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.wav")
	if err := os.WriteFile(p, EncodeWAV(sine(2400, 24000), 24000), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &FileSource{Path: p}
	out := make(chan []byte, 4)
	if err := s.Start(out); err != nil {
		t.Fatal(err)
	}
	a, b := <-out, <-out // erst 100 ms Ton, dann Stille
	s.Stop()
	s.Stop()
	if Level(a) < -20 || Level(b) != -90 {
		t.Errorf("Pegel %.1f / %.1f", Level(a), Level(b))
	}
	if err := (&FileSource{Path: "/gibt/es/nicht.wav"}).Start(out); err == nil {
		t.Error("fehlende Datei gestartet")
	}
}

func TestMonitorsFirst(t *testing.T) {
	got := MonitorsFirst([]Device{{ID: "1", Name: "Mikrofon"}, {ID: "2", Name: "Monitor of Lautsprecher"}, {ID: "3", Name: "monitor HDMI"}})
	if got[0].ID != "2" || !got[0].Default || got[1].ID != "3" || got[1].Default || got[2].ID != "1" {
		t.Errorf("%+v", got)
	}
}
