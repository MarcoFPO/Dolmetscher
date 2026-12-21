package audio

import (
	"encoding/hex"
	"fmt"
	"runtime"
	"strings"

	"dolmetscher/proto"

	"github.com/gen2brain/malgo"
)

// Output gibt PCM16 mono 24 kHz auf einem Gerät aus; fill wird vom Audio-Thread aufgerufen.
type Output interface {
	Start(fill func(out []byte)) error
	Stop()
}

// PlaybackDevices liefert die Ausgabegeräte; das Standardgerät des Systems ist Default.
func PlaybackDevices() ([]Device, error) {
	c, err := audioContext()
	if err != nil {
		return nil, err
	}
	infos, err := c.Devices(malgo.Playback)
	if err != nil {
		return nil, err
	}
	out := make([]Device, 0, len(infos))
	for _, d := range infos {
		out = append(out, Device{ID: d.ID.String(), Name: d.Name(), Default: d.IsDefault != 0})
	}
	return out, nil
}

// DeviceOutput spielt auf einem Ausgabegerät (ID leer = Standardgerät).
type DeviceOutput struct {
	ID  string
	dev *malgo.Device
}

func (o *DeviceOutput) Start(fill func([]byte)) error {
	c, err := audioContext()
	if err != nil {
		return err
	}
	cfg := malgo.DefaultDeviceConfig(malgo.Playback)
	cfg.Playback.Format = malgo.FormatS16
	cfg.Playback.Channels = 1
	cfg.SampleRate = proto.SampleRate
	cfg.PeriodSizeInMilliseconds = 20
	if o.ID != "" {
		id, err := malgo.ParseDeviceID(o.ID)
		if err != nil {
			return fmt.Errorf("Ausgabegerät: %w", err)
		}
		cfg.Playback.DeviceID = id.Pointer()
	}
	dev, err := malgo.InitDevice(c.Context, cfg, malgo.DeviceCallbacks{
		Data: func(out, _ []byte, _ uint32) { fill(out) },
	})
	if err != nil {
		return fmt.Errorf("Ausgabe starten: %w", err)
	}
	if err := dev.Start(); err != nil {
		dev.Uninit()
		return fmt.Errorf("Ausgabe starten: %w", err)
	}
	o.dev = dev
	return nil
}

func (o *DeviceOutput) Stop() {
	if o.dev != nil {
		_ = o.dev.Stop()
		o.dev.Uninit()
		o.dev = nil
	}
}

// Feedback prüft, ob die Sprachausgabe auf output wieder in der Aufnahme capture landen würde
// (Rückkopplung: die deutsche Ausgabe würde erneut erkannt und übersetzt). Leere IDs stehen für
// das Standardgerät. Lässt sich das Gerät nicht sicher bestimmen, gilt es als Rückkopplung.
func Feedback(captureID, outputID string, captures, outputs []Device) bool {
	out, ok := resolve(outputID, outputs)
	if !ok {
		return true
	}
	if runtime.GOOS == "windows" {
		// WASAPI-Loopback nimmt ein Wiedergabegerät auf: gleiche ID = gleiches Gerät
		cap, ok := resolve(captureID, outputs)
		return !ok || cap.ID == out.ID
	}
	cap, ok := resolve(captureID, captures)
	if !ok {
		return true
	}
	return monitorOf(cap, out)
}

// monitorOf: ist cap die Monitor-Quelle (PulseAudio/PipeWire) des Ausgabegeräts out?
func monitorOf(cap, out Device) bool {
	cid, oid := decodeID(cap.ID), decodeID(out.ID)
	if cid != "" && oid != "" && strings.TrimSuffix(cid, ".monitor") == oid {
		return true
	}
	return strings.TrimPrefix(cap.Name, "Monitor of ") == out.Name
}

// decodeID liefert den Gerätenamen hinter einer malgo-ID (hex), bei PulseAudio z. B. „alsa_output….monitor“.
func decodeID(id string) string {
	b, err := hex.DecodeString(id)
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(b), "\x00")
}

// resolve sucht ein Gerät; eine leere ID steht für das Standardgerät der Liste.
func resolve(id string, devs []Device) (Device, bool) {
	for _, d := range devs {
		if (id == "" && d.Default) || (id != "" && d.ID == id) {
			return d, true
		}
	}
	return Device{}, false
}
