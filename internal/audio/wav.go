package audio

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"time"

	"dolmetscher/proto"
)

// FileSource spielt eine WAV-Datei in Echtzeit ab (zum Testen ohne Soundkarte).
// Nach dem Dateiende folgt Stille, wie bei einem Lautsprecher ohne Ton.
type FileSource struct {
	Path string
	stop chan struct{}
}

func (s *FileSource) Start(out chan<- []byte) error {
	pcm, err := ReadWAV24k(s.Path)
	if err != nil {
		return err
	}
	s.stop = make(chan struct{})
	stop := s.stop
	go func() {
		const step = proto.SampleRate / 10 * 2 // 100 ms
		t0 := time.Now()
		for k := 0; ; k++ {
			chunk := make([]byte, step)
			if i := k * step; i < len(pcm) {
				copy(chunk, pcm[i:min(i+step, len(pcm))])
			}
			select {
			case out <- chunk:
			case <-stop:
				return
			}
			time.Sleep(time.Until(t0.Add(time.Duration(k+1) * 100 * time.Millisecond)))
		}
	}()
	return nil
}

func (s *FileSource) Stop() {
	if s.stop != nil {
		close(s.stop)
		s.stop = nil
	}
}

// ReadWAV24k liest WAV (PCM 16 bit oder Float 32 bit, beliebige Rate/Kanäle) als PCM16 mono 24 kHz.
func ReadWAV24k(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return DecodeWAV24k(raw)
}

// DecodeWAV24k wandelt WAV-Daten in PCM16 mono 24 kHz.
func DecodeWAV24k(raw []byte) ([]byte, error) {
	if len(raw) < 12 || string(raw[:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		return nil, errors.New("keine WAV-Datei")
	}
	var tag, ch, bits uint16
	var rate uint32
	var data []byte
	for p := 12; p+8 <= len(raw); {
		id, size := string(raw[p:p+4]), int(binary.LittleEndian.Uint32(raw[p+4:]))
		body := raw[p+8 : min(p+8+size, len(raw))]
		switch id {
		case "fmt ":
			if len(body) < 16 {
				return nil, errors.New("WAV: fmt-Block zu kurz")
			}
			tag, ch = binary.LittleEndian.Uint16(body), binary.LittleEndian.Uint16(body[2:])
			rate, bits = binary.LittleEndian.Uint32(body[4:]), binary.LittleEndian.Uint16(body[14:])
		case "data":
			data = body
		}
		p += 8 + size + size&1
	}
	if data == nil || ch == 0 || rate == 0 {
		return nil, errors.New("WAV ohne Daten")
	}
	var x []float64
	switch {
	case tag == 3 && bits == 32:
		for i := 0; i+4*int(ch) <= len(data); i += 4 * int(ch) {
			var s float64
			for c := 0; c < int(ch); c++ {
				s += float64(math.Float32frombits(binary.LittleEndian.Uint32(data[i+4*c:])))
			}
			x = append(x, s/float64(ch))
		}
	case tag == 1 && bits == 16:
		for i := 0; i+2*int(ch) <= len(data); i += 2 * int(ch) {
			var s float64
			for c := 0; c < int(ch); c++ {
				s += float64(int16(binary.LittleEndian.Uint16(data[i+2*c:]))) / 32768
			}
			x = append(x, s/float64(ch))
		}
	default:
		return nil, fmt.Errorf("WAV-Format %d/%d bit nicht unterstützt", tag, bits)
	}
	return resample16(x, float64(rate)), nil
}

// resample16 rechnet Abtastwerte (-1…1) linear auf 24 kHz um und liefert PCM16.
func resample16(x []float64, rate float64) []byte {
	if len(x) == 0 {
		return nil
	}
	n := int(float64(len(x)) * proto.SampleRate / rate)
	out := make([]byte, 2*n)
	for i := 0; i < n; i++ {
		pos := float64(i) * rate / proto.SampleRate
		j := int(pos)
		v := x[min(j, len(x)-1)]
		if j+1 < len(x) {
			v += (x[j+1] - x[j]) * (pos - float64(j))
		}
		binary.LittleEndian.PutUint16(out[2*i:], uint16(int16(math.Max(-1, math.Min(1, v))*32767)))
	}
	return out
}

// Level liefert den Pegel eines PCM16-Stücks in dBFS (-90 … 0).
func Level(pcm []byte) float64 {
	n := len(pcm) / 2
	if n == 0 {
		return -90
	}
	var sum float64
	for i := 0; i < n; i++ {
		v := float64(int16(binary.LittleEndian.Uint16(pcm[2*i:]))) / 32768
		sum += v * v
	}
	return math.Max(-90, 10*math.Log10(sum/float64(n)+1e-9))
}

// EncodeWAV verpackt PCM16 mono als WAV (für Tests und Exporte).
func EncodeWAV(pcm []byte, rate int) []byte {
	b := make([]byte, 44+len(pcm))
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(36+len(pcm)))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], 1)
	binary.LittleEndian.PutUint32(b[24:], uint32(rate))
	binary.LittleEndian.PutUint32(b[28:], uint32(rate*2))
	binary.LittleEndian.PutUint16(b[32:], 2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], uint32(len(pcm)))
	copy(b[44:], pcm)
	return b
}
