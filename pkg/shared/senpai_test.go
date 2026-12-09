package shared

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/picosh/pico/pkg/db"
	"github.com/picosh/pico/pkg/pssh"
	"golang.org/x/crypto/ssh"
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

type fakeTokenDB struct {
	db.TokenDB
	removed chan string
}

func (f *fakeTokenDB) InsertTemporaryToken(string, string, time.Time) (string, string, error) {
	return "token-id", "secret", nil
}

func (f *fakeTokenDB) RemoveToken(id string) error {
	f.removed <- id
	return nil
}

// A client that drops its connection while chat is up ends senpai and
// removes the chat token.
func TestRunSenpaiEndsWhenClientDisconnects(t *testing.T) {
	// The bouncer hangs up on every connection, so senpai keeps reconnecting
	// for as long as it runs.
	irc, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = irc.Close() }()
	go func() {
		for {
			conn, err := irc.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	prevAddr := senpaiAddr
	senpaiAddr = irc.Addr().String()
	defer func() { senpaiAddr = prevAddr }()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}

	tokens := &fakeTokenDB{removed: make(chan string, 1)}
	started := make(chan struct{})
	ended := make(chan struct{})
	server := pssh.NewSSHServer(ctx, slog.New(slog.DiscardHandler), &pssh.SSHServerConfig{
		ListenAddr: "127.0.0.1:0",
		ServerConfig: &ssh.ServerConfig{
			NoClientAuth: true,
			NoClientAuthCallback: func(ssh.ConnMetadata) (*ssh.Permissions, error) {
				return &ssh.Permissions{Extensions: map[string]string{}}, nil
			},
		},
		Middleware: []pssh.SSHServerMiddleware{
			func(next pssh.SSHServerHandler) pssh.SSHServerHandler {
				return func(sesh *pssh.SSHServerConnSession) error {
					close(started)
					defer close(ended)
					return RunSenpai(sesh, tokens, &db.User{ID: "user-id", Name: "tester"})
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

	client, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{User: "tester", HostKeyCallback: ssh.InsecureIgnoreHostKey()})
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
	// Wait for senpai to draw before hanging up.
	if _, err := stdout.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	_ = client.Close()

	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("senpai still running after the client disconnected")
	}
	select {
	case <-tokens.removed:
	default:
		t.Fatal("chat token was not removed")
	}
}
