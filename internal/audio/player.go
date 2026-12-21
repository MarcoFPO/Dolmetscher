package audio

import (
	"encoding/binary"
	"sync"
	"time"

	"dolmetscher/proto"
)

// bytesPerMs: PCM16 mono mit proto.SampleRate.
const bytesPerMs = proto.SampleRate * 2 / 1000

// Player puffert die Sprachausgabe (PCM16 mono 24 kHz) satzweise und liefert sie an das Ausgabegerät (Fill).
//
//   - Jitter-Puffer: ein Satz beginnt erst, wenn prebuffer Audio da ist (oder der Satz vollständig ist).
//     Läuft der Puffer mitten im Satz leer, wird erneut so lange gesammelt.
//   - Rückstau: liegt mehr als maxQueue ungespieltes Audio vor, werden die ältesten noch nicht begonnenen
//     Sätze verworfen; Write/Begin melden deren seq, damit die Oberfläche sie markieren kann.
//
// Alle Methoden sind nebenläufig nutzbar; Fill wird vom Audio-Thread aufgerufen und blockiert nie lange.
type Player struct {
	mu        sync.Mutex
	queue     []*sentence
	gain      float64 // 0…1
	prebuffer int     // Bytes
	maxQueue  int     // Bytes
}

type sentence struct {
	seq     int
	data    []byte
	pos     int
	done    bool // speech_end empfangen
	started bool // Wiedergabe hat begonnen (nach dem Jitter-Puffer)
}

// NewPlayer erstellt einen Player mit Jitter-Puffer prebuffer und Rückstau-Grenze maxQueue.
func NewPlayer(prebuffer, maxQueue time.Duration) *Player {
	return &Player{gain: 1, prebuffer: int(prebuffer.Milliseconds()) * bytesPerMs, maxQueue: int(maxQueue.Milliseconds()) * bytesPerMs}
}

// SetVolume setzt die Lautstärke 0…100 (quadratisch, damit der Regler gleichmäßiger wirkt).
func (p *Player) SetVolume(v int) {
	v = max(0, min(100, v))
	p.mu.Lock()
	p.gain = float64(v*v) / 10000
	p.mu.Unlock()
}

// Begin kündigt einen neuen Satz an (speech_start). Rückgabe: wegen Rückstau verworfene Sätze.
func (p *Player) Begin(seq int) []int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.queue = append(p.queue, &sentence{seq: seq})
	return p.trimLocked()
}

// Write hängt Audio an den Satz seq an (unbekannte oder verworfene Sätze werden ignoriert).
func (p *Player) Write(seq int, pcm []byte) []int {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.findLocked(seq)
	if s == nil {
		return nil
	}
	s.data = append(s.data, pcm...)
	return p.trimLocked()
}

// End markiert den Satz seq als vollständig (speech_end).
func (p *Player) End(seq int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s := p.findLocked(seq); s != nil {
		s.done = true
	}
}

// Clear verwirft alles, was noch nicht gespielt wurde.
func (p *Player) Clear() {
	p.mu.Lock()
	p.queue = nil
	p.mu.Unlock()
}

// Queued ist die Dauer des noch nicht gespielten Audios.
func (p *Player) Queued() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return time.Duration(p.queuedLocked()/bytesPerMs) * time.Millisecond
}

// Playing meldet den Satz, der gerade zu hören ist (0 = keiner).
func (p *Player) Playing() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.queue) > 0 && p.queue[0].started {
		return p.queue[0].seq
	}
	return 0
}

func (p *Player) findLocked(seq int) *sentence {
	for i := len(p.queue) - 1; i >= 0; i-- {
		if p.queue[i].seq == seq {
			return p.queue[i]
		}
	}
	return nil
}

func (p *Player) queuedLocked() int {
	n := 0
	for _, s := range p.queue {
		n += len(s.data) - s.pos
	}
	return n
}

// trimLocked verwirft die ältesten noch nicht begonnenen Sätze, solange der Rückstau über maxQueue liegt.
func (p *Player) trimLocked() []int {
	var skipped []int
	for p.maxQueue > 0 && p.queuedLocked() > p.maxQueue {
		i := 0
		if len(p.queue) > 0 && p.queue[0].started {
			i = 1 // der laufende Satz wird zu Ende gespielt
		}
		if i >= len(p.queue) {
			break
		}
		skipped = append(skipped, p.queue[i].seq)
		p.queue = append(p.queue[:i], p.queue[i+1:]...)
	}
	return skipped
}

// Fill füllt out (PCM16 mono) für das Ausgabegerät; fehlt Audio, wird mit Stille aufgefüllt.
func (p *Player) Fill(out []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for len(out) > 0 {
		if len(p.queue) == 0 {
			break
		}
		s := p.queue[0]
		avail := len(s.data) - s.pos
		if !s.started {
			if avail < p.prebuffer && !s.done {
				break // Jitter-Puffer füllt sich noch
			}
			s.started = true
		}
		if avail == 0 {
			if s.done {
				p.queue = p.queue[1:]
				continue
			}
			s.started = false // Puffer mitten im Satz leer: neu sammeln
			break
		}
		n := min(avail, len(out)) &^ 1
		if n == 0 {
			break
		}
		p.copyGain(out[:n], s.data[s.pos:s.pos+n])
		s.pos += n
		out = out[n:]
		if s.pos > 1<<16 { // Gespieltes freigeben
			s.data = append([]byte(nil), s.data[s.pos:]...)
			s.pos = 0
		}
	}
	clear(out)
}

func (p *Player) copyGain(dst, src []byte) {
	if p.gain >= 1 {
		copy(dst, src)
		return
	}
	for i := 0; i+1 < len(src); i += 2 {
		v := float64(int16(binary.LittleEndian.Uint16(src[i:]))) * p.gain
		binary.LittleEndian.PutUint16(dst[i:], uint16(int16(v)))
	}
}
