//go:build !windows

package clientcore

import (
	"os"
	"syscall"
)

// Signale, bei denen der Client die Sitzung mit Stop-Signal (Grund "signal") beendet.
var StopSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}
