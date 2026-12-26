package audio

import (
	"log"
	"runtime"
	"time"
)

// captureStream ist eine offene Aufnahme. Alle Aufrufe kommen aus demselben Betriebssystem-Thread wie das Öffnen.
type captureStream interface {
	read() ([]byte, error) // wartet nur kurz (etwa 100 ms); nil = gerade nichts da
	close()
}

// reopeningSource liest eine Aufnahme und öffnet sie nach einem Fehler immer wieder in derselben Art, z. B. nach
// einem Neustart des Audiodienstes. Einen Wechsel auf eine andere Aufnahmeart gibt es hier bewusst nicht.
type reopeningSource struct {
	open   func() (captureStream, error)
	wait   time.Duration // Pause vor jedem neuen Versuch
	report func(error)   // Unterbrechung (einmal je Ausfall), nil = Aufnahme läuft wieder

	stop, done chan struct{}
}

// Start kehrt erst zurück, wenn die Aufnahme läuft oder gescheitert ist.
func (s *reopeningSource) Start(out chan<- []byte) error {
	stop, done, started := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		defer close(done)
		runtime.LockOSThread() // COM gilt je Betriebssystem-Thread
		defer runtime.UnlockOSThread()
		st, err := s.open()
		started <- err
		if err == nil {
			s.run(st, out, stop)
		}
	}()
	if err := <-started; err != nil {
		return err
	}
	s.stop, s.done = stop, done
	return nil
}

// Stop beendet die Aufnahme; danach kommt keine Meldung mehr.
func (s *reopeningSource) Stop() {
	if s.stop != nil {
		close(s.stop)
		<-s.done
		s.stop = nil
	}
}

func (s *reopeningSource) run(st captureStream, out chan<- []byte, stop <-chan struct{}) {
	down := false
	for {
		if st != nil {
			err := s.read(st, out, stop, &down)
			st.close()
			if err == nil {
				return // gestoppt
			}
			if !down {
				down = true
				log.Printf("Aufnahme unterbrochen: %v", err)
				s.report(err)
			}
		}
		select {
		case <-stop:
			return
		case <-time.After(s.wait):
		}
		var err error
		if st, err = s.open(); err != nil {
			st = nil // nächster Versuch
		}
	}
}

// read liest bis stop (nil) oder bis zu einem Fehler. Erst ein gelungenes Lesen beendet einen Ausfall (down):
// Lässt sich die Aufnahme zwar öffnen, aber nicht lesen, bleibt es bei der einen Meldung.
func (s *reopeningSource) read(st captureStream, out chan<- []byte, stop <-chan struct{}, down *bool) error {
	for {
		select {
		case <-stop:
			return nil
		default:
		}
		b, err := st.read()
		if err != nil {
			return err
		}
		if *down {
			*down = false
			log.Print("Aufnahme läuft wieder")
			s.report(nil)
		}
		if b == nil {
			continue
		}
		select {
		case out <- b:
		default: // Verbindung hängt: lieber Audio verwerfen als die Aufnahme blockieren
		}
	}
}
