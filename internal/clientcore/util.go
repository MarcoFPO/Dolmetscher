package clientcore

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

func hostname() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "client"
	}
	return h
}

func baseName(p string) string { return filepath.Base(p) }

// SetupLog schreibt das Log zusätzlich nach <dir>/client.log.
func SetupLog(dir string) {
	_ = os.MkdirAll(dir, 0o755)
	if lf, err := os.OpenFile(filepath.Join(dir, "client.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		log.SetOutput(lenientWriter{os.Stderr, lf})
	}
}

// Open öffnet eine URL oder einen Ordner mit dem Standardprogramm des Systems.
func Open(target string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	case "darwin":
		cmd = exec.Command("open", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	return cmd.Start()
}

// OpenDir öffnet einen Ordner im Dateimanager.
func OpenDir(dir string) error {
	if runtime.GOOS == "windows" {
		return exec.Command("explorer", dir).Start()
	}
	return Open(dir)
}

// lenientWriter schreibt in alle Ziele und ignoriert Fehler einzelner Ziele
// (unter Windows ohne Konsole ist Stderr ungültig; io.MultiWriter bräche dort ab).
type lenientWriter []interface{ Write([]byte) (int, error) }

func (w lenientWriter) Write(p []byte) (int, error) {
	for _, x := range w {
		_, _ = x.Write(p)
	}
	return len(p), nil
}
