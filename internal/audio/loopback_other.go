//go:build !windows

package audio

// OwnExcludedSupported: Die Aufnahme ohne eigene Sprachausgabe gibt es nur unter Windows.
const OwnExcludedSupported = false

// NewOwnExcludedSource gibt es nur unter Windows (siehe loopback_windows.go).
func NewOwnExcludedSource(func(error)) Source { return nil }
