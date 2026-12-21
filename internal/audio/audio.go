// Package audio kapselt die Audio-Ein- und -Ausgabe der Clients (miniaudio über malgo):
// Lautsprecher-Mitschnitt (Windows: WASAPI-Loopback, Linux: PulseAudio/PipeWire-Monitor),
// WAV-Dateien als Testquelle und die Gerätelisten.
package audio

import (
	"fmt"
	"runtime"
	"strings"
	"sync"

	"dolmetscher/proto"

	"github.com/gen2brain/malgo"
)

// Device ist ein auswählbares Audiogerät (Quelle oder Ausgabe).
type Device struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Default bool   `json:"default"`
}

// Source liefert PCM16 mono 24 kHz in beliebig großen Stücken.
type Source interface {
	Start(out chan<- []byte) error
	Stop()
}

var (
	ctxOnce sync.Once
	ctxVal  *malgo.AllocatedContext
	ctxErr  error
)

func audioContext() (*malgo.AllocatedContext, error) {
	ctxOnce.Do(func() {
		ctxVal, ctxErr = malgo.InitContext(nil, malgo.ContextConfig{}, nil)
	})
	if ctxErr != nil {
		return nil, fmt.Errorf("Audio-System: %w", ctxErr)
	}
	return ctxVal, nil
}

// loopbackKind: Windows nimmt Wiedergabegeräte per WASAPI-Loopback auf,
// Linux nimmt die „Monitor“-Quellen von PulseAudio/PipeWire als normale Aufnahmegeräte.
func loopbackKind() malgo.DeviceType {
	if runtime.GOOS == "windows" {
		return malgo.Playback
	}
	return malgo.Capture
}

// CaptureDevices liefert die Quellen für den Lautsprecher-Mitschnitt; die empfohlene ist Default.
func CaptureDevices() ([]Device, error) {
	c, err := audioContext()
	if err != nil {
		return nil, err
	}
	infos, err := c.Devices(loopbackKind())
	if err != nil {
		return nil, err
	}
	var out []Device
	for _, d := range infos {
		dev := Device{ID: d.ID.String(), Name: d.Name()}
		if runtime.GOOS == "windows" {
			dev.Name = "Lautsprecher: " + dev.Name
			dev.Default = d.IsDefault != 0
		}
		out = append(out, dev)
	}
	if runtime.GOOS != "windows" {
		out = MonitorsFirst(out)
	}
	return out, nil
}

// MonitorsFirst sortiert Monitor-Quellen (Linux) nach vorn und schlägt die erste davon vor.
func MonitorsFirst(devs []Device) []Device {
	var mon, rest []Device
	for _, d := range devs {
		if strings.Contains(strings.ToLower(d.Name), "monitor") {
			mon = append(mon, d)
		} else {
			rest = append(rest, d)
		}
	}
	if len(mon) > 0 {
		mon[0].Default = true
	}
	return append(mon, rest...)
}

// DeviceSource nimmt die Lautsprecher-Ausgabe eines Geräts auf (ID leer = Standardgerät).
type DeviceSource struct {
	ID  string
	dev *malgo.Device
}

func (s *DeviceSource) Start(out chan<- []byte) error {
	c, err := audioContext()
	if err != nil {
		return err
	}
	typ := malgo.Capture
	if runtime.GOOS == "windows" {
		typ = malgo.Loopback
	}
	cfg := malgo.DefaultDeviceConfig(typ)
	cfg.Capture.Format = malgo.FormatS16
	cfg.Capture.Channels = 1
	cfg.SampleRate = proto.SampleRate
	cfg.PeriodSizeInMilliseconds = 20
	if s.ID != "" {
		id, err := malgo.ParseDeviceID(s.ID)
		if err != nil {
			return fmt.Errorf("Gerät: %w", err)
		}
		cfg.Capture.DeviceID = id.Pointer()
	}
	dev, err := malgo.InitDevice(c.Context, cfg, malgo.DeviceCallbacks{
		Data: func(_, in []byte, _ uint32) {
			b := make([]byte, len(in))
			copy(b, in)
			select {
			case out <- b:
			default: // Verbindung hängt: lieber Audio verwerfen als den Audio-Thread blockieren
			}
		},
	})
	if err != nil {
		return fmt.Errorf("Aufnahme starten: %w", err)
	}
	if err := dev.Start(); err != nil {
		dev.Uninit()
		return fmt.Errorf("Aufnahme starten: %w", err)
	}
	s.dev = dev
	return nil
}

func (s *DeviceSource) Stop() {
	if s.dev != nil {
		_ = s.dev.Stop()
		s.dev.Uninit()
		s.dev = nil
	}
}
