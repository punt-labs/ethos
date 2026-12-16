//go:build !windows

package diagnostic

import (
	"log/slog"

	"github.com/punt-labs/punt-observe-go/logging"
)

// Open returns a process logger and its cleanup, falling back to a discard sink.
// A test run whose HOME is not a temporary directory gets the discard sink, so
// tests never write into the developer's real log.
func Open(role string) (*slog.Logger, func(), error) {
	if !homeWritable() {
		return Discard(), func() {}, nil
	}
	h, err := logging.New("ethos", role)
	if err != nil {
		return Discard(), func() {}, err
	}
	return slog.New(h).With("component", "ethos."+role), func() { _ = h.Close() }, nil
}
