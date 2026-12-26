package audio

// #cgo LDFLAGS: -lole32
// #include "loopback_windows.h"
import "C"

import (
	"fmt"
	"time"
	"unsafe"

	"dolmetscher/proto"
)

// OwnExcludedSupported: Gibt es die Aufnahme ohne eigene Sprachausgabe auf dieser Plattform?
const OwnExcludedSupported = true

// NewOwnExcludedSource nimmt auf, was Windows auf ALLEN Ausgabegeräten abspielt, außer dem Ton des eigenen
// Prozesses und seiner Kindprozesse (WASAPI-Prozess-Loopback, laut Microsoft ab Build 20348). Ob Windows das
// kann, zeigt erst Start. report meldet eine Unterbrechung und mit nil, dass die Aufnahme wieder läuft.
func NewOwnExcludedSource(report func(error)) Source {
	return &reopeningSource{open: openOwnExcluded, wait: time.Second, report: report}
}

type ownExcludedStream struct{ p *C.pl_capture }

func openOwnExcluded() (captureStream, error) {
	var p *C.pl_capture
	var step *C.char
	if hr := C.pl_open(proto.SampleRate, &p, &step); hr < 0 {
		return nil, fmt.Errorf("%s: HRESULT 0x%08X", C.GoString(step), uint32(hr))
	}
	return ownExcludedStream{p}, nil
}

func (s ownExcludedStream) read() ([]byte, error) {
	var data unsafe.Pointer
	var frames C.uint32_t
	if hr := C.pl_next(s.p, &data, &frames); hr < 0 {
		return nil, fmt.Errorf("Lesen: HRESULT 0x%08X", uint32(hr))
	}
	if frames == 0 {
		return nil, nil
	}
	b := make([]byte, int(frames)*2) // PCM16 mono; ohne Daten bleibt es Stille
	if data != nil {
		copy(b, unsafe.Slice((*byte)(data), len(b)))
	}
	if hr := C.pl_release(s.p, frames); hr < 0 {
		return nil, fmt.Errorf("Freigeben: HRESULT 0x%08X", uint32(hr))
	}
	return b, nil
}

func (s ownExcludedStream) close() { C.pl_close(s.p) }
