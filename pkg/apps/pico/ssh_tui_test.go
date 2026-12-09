package pico

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"log/slog"
	"testing"
	"time"

	"github.com/picosh/pico/pkg/db/stub"
	"github.com/picosh/pico/pkg/pssh"
	"github.com/picosh/pico/pkg/tui"
	"golang.org/x/crypto/ssh"
)

// A client that drops its connection while the TUI is up, without quitting
// from the menu, ends the TUI and its session.
func TestTuiEndsWhenClientDisconnects(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	logger := slog.New(slog.DiscardHandler)
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	_, userPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	userSigner, err := ssh.NewSignerFromKey(userPriv)
	if err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{})
	ended := make(chan struct{})
	server := pssh.NewSSHServer(ctx, logger, &pssh.SSHServerConfig{
		ListenAddr: "127.0.0.1:0",
		ServerConfig: &ssh.ServerConfig{
			PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
				return &ssh.Permissions{Extensions: map[string]string{
					"pubkey": string(ssh.MarshalAuthorizedKey(key)),
				}}, nil
			},
		},
		Middleware: []pssh.SSHServerMiddleware{
			func(next pssh.SSHServerHandler) pssh.SSHServerHandler {
				return func(sesh *pssh.SSHServerConnSession) error {
					close(started)
					defer close(ended)
					shrd := &tui.SharedModel{
						Session: sesh,
						Dbpool:  stub.NewStubDB(logger),
						Logger:  logger,
					}
					return pssh.PtyMdw(createTui(shrd))(next)(sesh)
				}
			},
		},
	})
	server.Config.AddHostKey(hostSigner)
	go func() { _ = server.ListenAndServe() }()

	var addr string
	for range 50 {
		server.Mu.Lock()
		if server.Listener != nil {
			addr = server.Listener.Addr().String()
		}
		server.Mu.Unlock()
		if addr != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if addr == "" {
		t.Fatal("server listener not ready")
	}

	client, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User:            "anon",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(userSigner)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		t.Fatal(err)
	}
	session, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := session.RequestPty("xterm-256color", 40, 120, ssh.TerminalModes{}); err != nil {
		t.Fatal(err)
	}
	if err := session.Shell(); err != nil {
		t.Fatal(err)
	}
	<-started
	// Wait for the TUI to draw before hanging up.
	if _, err := stdout.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	_ = client.Close()

	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("TUI still running after the client disconnected")
	}
}
