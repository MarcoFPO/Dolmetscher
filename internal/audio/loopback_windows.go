package audio

// #cgo LDFLAGS: -lole32
// #include "loopback_windows.h"
import "C"

import (
	"fmt"
	"log"
	"runtime"
	"time"
	"unsafe"

	"dolmetscher/proto"
)

// ownExcludedSource nimmt auf, was Windows auf ALLEN Ausgabegeräten abspielt, außer dem Ton des eigenen
// Prozesses und seiner Kindprozesse (WASAPI-Prozess-Loopback, laut Microsoft ab Build 20348).
type ownExcludedSource struct {
	stop, done chan struct{}
}

// NewOwnExcludedSource liefert die Aufnahme ohne eigene Sprachausgabe; ob Windows sie kann, zeigt erst Start.
func NewOwnExcludedSource() Source { return &ownExcludedSource{} }

// OwnExcludedSupported: Gibt es diese Aufnahmeart auf dieser Plattform?
const OwnExcludedSupported = true

// Start kehrt erst zurück, wenn die Aufnahme läuft oder gescheitert ist.
func (s *ownExcludedSource) Start(out chan<- []byte) error {
	stop, done, started := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		defer close(done)
		runtime.LockOSThread() // COM gilt je Betriebssystem-Thread
		defer runtime.UnlockOSThread()
		p, err := openOwnExcluded()
		started <- err
		for err == nil {
			err = readOwnExcluded(p, out, stop)
			C.pl_close(p)
			if err == nil {
				return // gestoppt
			}
			// Nur in derselben Art neu öffnen: Ein Wechsel auf normalen Loopback nähme die eigene Ausgabe auf.
			log.Printf("Aufnahme ohne eigene Sprachausgabe unterbrochen: %v", err)
			for err != nil {
				select {
				case <-stop:
					return
				case <-time.After(time.Second):
				}
				p, err = openOwnExcluded()
			}
		}
	}()
	if err := <-started; err != nil {
		return err
	}
	s.stop, s.done = stop, done
	return nil
}

func (s *ownExcludedSource) Stop() {
	if s.stop != nil {
		close(s.stop)
		<-s.done
		s.stop = nil
	}
}

func openOwnExcluded() (*C.pl_capture, error) {
	var p *C.pl_capture
	var step *C.char
	if hr := C.pl_open(proto.SampleRate, &p, &step); hr < 0 {
		return nil, fmt.Errorf("%s: HRESULT 0x%08X", C.GoString(step), uint32(hr))
	}
	return p, nil
}

// readOwnExcluded liest bis stop (nil) oder bis zu einem Fehler, z. B. nach einem Neustart des Audiodienstes.
func readOwnExcluded(p *C.pl_capture, out chan<- []byte, stop <-chan struct{}) error {
	for {
		select {
		case <-stop:
			return nil
		default:
		}
		var data unsafe.Pointer
		var frames C.uint32_t
		if hr := C.pl_next(p, &data, &frames); hr < 0 {
			return fmt.Errorf("Lesen: HRESULT 0x%08X", uint32(hr))
		}
		if frames == 0 {
			continue
		}
		b := make([]byte, int(frames)*2) // PCM16 mono; ohne Daten bleibt es Stille
		if data != nil {
			copy(b, unsafe.Slice((*byte)(data), len(b)))
		}
		if hr := C.pl_release(p, frames); hr < 0 {
			return fmt.Errorf("Freigeben: HRESULT 0x%08X", uint32(hr))
		}
		select {
		case out <- b:
		default: // Verbindung hängt: lieber Audio verwerfen als die Aufnahme blockieren
		}
	}
}
