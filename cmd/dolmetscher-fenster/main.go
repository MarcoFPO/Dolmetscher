// dolmetscher-fenster (Variante B, Fenster-Client): zeigt die Übersetzung der Lautsprecher-Ausgabe (Vorgabe Deutsch)
// in einem eigenen, frei skalierbaren Fenster (Gio). Die Logik liegt in internal/clientcore.
package main

import (
	"flag"
	"log"
	"os"
	"os/signal"

	"dolmetscher/internal/clientcore"
	"dolmetscher/proto"

	"gioui.org/app"
)

var version = "dev"

func main() {
	server := flag.String("server", "", "Dolmetscher-Server, z. B. ws://server:8090/ws (sonst gespeicherter Wert)")
	file := flag.String("file", "", "statt Lautsprecher eine WAV-Datei in Echtzeit senden (Test)")
	autostart := flag.Bool("start", false, "sofort mit der Übersetzung beginnen")
	flag.Parse()

	dir := clientcore.DefaultDir()
	clientcore.SetupLog(dir)
	block := ""
	release, err := clientcore.AcquireInstance("")
	if err != nil {
		block = err.Error() + " – bitte den anderen Client beenden"
		log.Print(block)
		release = func() {}
	}

	e := clientcore.New(clientcore.Options{Dir: dir, Version: version, File: *file})
	if *server != "" {
		c := e.Config()
		c.Server = *server
		_ = e.SetConfig(c)
	}
	log.Printf("dolmetscher-fenster %s", version)
	u := newUI(e, block)
	u.w = new(app.Window)
	u.w.Option(u.windowOptions()...)
	go u.follow()

	shutdown := func(reason string) {
		u.saveWindow()
		e.Stop(reason)
		release()
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, clientcore.StopSignals...)
	go func() {
		s := <-sig
		log.Printf("Signal %v – beende Sitzung", s)
		shutdown(proto.StopSignal)
		os.Exit(0)
	}()

	go func() {
		if *autostart && block == "" {
			go e.Start(e.Config())
		}
		if err := u.run(); err != nil {
			log.Printf("Fenster: %v", err)
		}
		shutdown(proto.StopBeenden)
		os.Exit(0)
	}()
	app.Main()
}
