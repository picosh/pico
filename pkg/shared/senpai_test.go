package shared

import (
	"context"
	"testing"

	"github.com/picosh/pico/pkg/pssh"
)

func TestVConsoleReadReleasesWindowLockOnDisconnect(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	console := &VConsole{
		Session:  &pssh.SSHServerConnSession{Ctx: ctx},
		readReq:  make(chan []byte, 1),
		dataChan: make(chan consoleData),
	}
	// A pending read takes us straight to console setup, where the send
	// can only finish through cancellation.
	console.readReq <- make([]byte, 16)
	_, _ = console.Read(make([]byte, 16))

	if !console.windowMu.TryLock() {
		t.Fatal("disconnect left the window mutex locked")
	}
	console.windowMu.Unlock()
}
