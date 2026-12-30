package pico

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/picosh/pico/pkg/db"
	"github.com/picosh/pico/pkg/db/stub"
	"github.com/picosh/pico/pkg/pssh"
	"github.com/picosh/pico/pkg/shared"
	"golang.org/x/crypto/ssh"
)

type cliTestDB struct {
	*certsDB
	features map[string]*db.FeatureFlag
	tunsLogs []*db.TunsEventLog
}

func (d *cliTestDB) FindUserByName(name string) (*db.User, error) {
	for _, u := range d.users {
		if u.Name == name {
			user := *u
			return &user, nil
		}
	}
	return nil, errors.New("user not found")
}

func (d *cliTestDB) FindFeature(userID, name string) (*db.FeatureFlag, error) {
	if ff, ok := d.features[userID+":"+name]; ok {
		return ff, nil
	}
	return nil, errors.New("feature not found")
}

func (d *cliTestDB) FindTunsEventLogs(userID string) ([]*db.TunsEventLog, error) {
	return d.tunsLogs, nil
}

func TestUserCommandImpersonation(t *testing.T) {
	now := time.Now()
	expires := now.Add(time.Hour)
	logs, err := os.CreateTemp(t.TempDir(), "logs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logs.Close() })
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	adminKey := newSigner(t)
	aliceKey := newSigner(t)
	bobKey := newSigner(t)

	cdb := &certsDB{
		StubDB: stub.NewStubDB(logger),
		users: map[string]*db.User{
			"admin-id": {ID: "admin-id", Name: "root", CreatedAt: &now},
			"alice-id": {ID: "alice-id", Name: "alice", CreatedAt: &now},
			"bob-id":   {ID: "bob-id", Name: "bob", CreatedAt: &now},
		},
		keys: []*db.PublicKey{
			{ID: "k-admin", UserID: "admin-id", Name: "root-key", Key: shared.KeyForKeyText(adminKey.PublicKey()), CreatedAt: &now},
			{ID: "k-alice", UserID: "alice-id", Name: "alice-key", Key: shared.KeyForKeyText(aliceKey.PublicKey()), CreatedAt: &now},
			{ID: "k-bob", UserID: "bob-id", Name: "bob-key", Key: shared.KeyForKeyText(bobKey.PublicKey()), CreatedAt: &now},
		},
	}

	testDB := &cliTestDB{
		certsDB: cdb,
		features: map[string]*db.FeatureFlag{
			"admin-id:admin": {ID: "ff-admin", UserID: "admin-id", Name: "admin", ExpiresAt: &expires},
		},
	}

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	auth := shared.NewSshAuthHandler(testDB, logger, "pico")
	server, err := pssh.NewSSHServerWithConfig(ctx, logger, "pico", "127.0.0.1", "0", "", filepath.Join(t.TempDir(), "host_key"),
		auth.OpenPubkeyAuthHandler,
		[]pssh.SSHServerMiddleware{
			Middleware(&CliHandler{DBPool: testDB, Logger: logger}),
			pssh.LogMiddleware(NewUploadHandler(testDB, &Config{}), testDB),
		}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.ListenAndServe() }()

	addr := ""
	for deadline := time.Now().Add(5 * time.Second); addr == "" && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		server.Mu.Lock()
		if server.Listener != nil {
			addr = server.Listener.Addr().String()
		}
		server.Mu.Unlock()
	}

	run := func(sshUser string, signer ssh.Signer, command string) string {
		t.Helper()
		client, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{
			User:            sshUser,
			Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
			HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		})
		if err != nil {
			t.Fatalf("ssh dial %s: %v", sshUser, err)
		}
		defer func() { _ = client.Close() }()
		session, err := client.NewSession()
		if err != nil {
			t.Fatalf("new session: %v", err)
		}
		out, err := session.CombinedOutput(command)
		if missing := (*ssh.ExitMissingError)(nil); errors.As(err, &missing) {
			err = nil
		}
		if err != nil {
			t.Fatalf("command %q as %s failed: %v (%s)", command, sshUser, err, out)
		}
		return string(out)
	}

	tests := []struct {
		name     string
		sshUser  string
		signer   ssh.Signer
		wantName string
		wantID   string
	}{
		{
			name:     "admin impersonates alice",
			sshUser:  "admin__alice",
			signer:   adminKey,
			wantName: "alice",
			wantID:   "alice-id",
		},
		{
			name:     "non-admin cannot impersonate alice",
			sshUser:  "admin__alice",
			signer:   bobKey,
			wantName: "bob",
			wantID:   "bob-id",
		},
		{
			name:     "normal login",
			sshUser:  "alice",
			signer:   aliceKey,
			wantName: "alice",
			wantID:   "alice-id",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := run(tt.sshUser, tt.signer, "user")
			lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(out, "\r\n", "\n")), "\n")
			if len(lines) < 2 {
				t.Fatalf("unexpected output: %q", out)
			}
			if lines[0] != tt.wantName || lines[1] != tt.wantID {
				t.Errorf("got user (%q, %q), want (%q, %q)", lines[0], lines[1], tt.wantName, tt.wantID)
			}
		})
	}

	if out := run("admin__alice", adminKey, "certs revoke id:fixture --write"); !strings.Contains(out, "revoked id:fixture") {
		t.Fatalf("unexpected revocation output: %q", out)
	}
	if out := run("alice", aliceKey, "notifications"); !strings.Contains(out, "no notifications") {
		t.Fatalf("unexpected notifications output: %q", out)
	}
	want := map[string]bool{"connect": true, "revoked certs": true}
	data, err := os.ReadFile(logs.Name())
	if err != nil {
		t.Fatal(err)
	}
	for line := range bytes.SplitSeq(bytes.TrimSpace(data), []byte{'\n'}) {
		var record map[string]any
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatal(err)
		}
		msg := shared.AnyToStr(record, "msg")
		if (msg == "connect" && record["impersonatedUser"] == "alice") || msg == "revoked certs" {
			if record["user"] != "root" || record["userId"] != "admin-id" || !shared.LogVisibleTo(record, cdb.users["admin-id"]) || shared.LogVisibleTo(record, cdb.users["alice-id"]) {
				t.Fatalf("unexpected impersonated log: %s", line)
			}
			delete(want, msg)
		}
	}
	if len(want) != 0 {
		t.Errorf("missing impersonated logs: %v", want)
	}
}

func TestNotificationsCommand(t *testing.T) {
	created := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	expires := time.Now().UTC().AddDate(0, 0, 5)
	logTime := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)

	t.Run("empty feed", func(t *testing.T) {
		sesh := &fakeSession{}
		cmd := &Cmd{
			User:    &db.User{ID: "u1", Name: "alice"},
			Session: sesh,
			Dbpool:  stub.NewStubDB(slog.New(slog.DiscardHandler)),
		}
		if err := cmd.notifications(); err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(sesh.String()) != "no notifications" {
			t.Fatalf("got %q, want %q", sesh.String(), "no notifications")
		}
	})

	t.Run("formatted feed output", func(t *testing.T) {
		sesh := &fakeSession{}
		testDB := &cliTestDB{
			certsDB: &certsDB{StubDB: stub.NewStubDB(slog.New(slog.DiscardHandler))},
			features: map[string]*db.FeatureFlag{
				"u1:plus": {Name: "plus", CreatedAt: &created, ExpiresAt: &expires},
			},
			tunsLogs: []*db.TunsEventLog{
				{
					EventType:      "connect",
					ConnectionType: "ssh",
					RemoteAddr:     "127.0.0.1",
					TunnelType:     "tcp",
					TunnelID:       "my-tun",
					ServerID:       "tuns-1",
					CreatedAt:      &logTime,
				},
			},
		}
		cmd := &Cmd{
			User:    &db.User{ID: "u1", Name: "alice"},
			Session: sesh,
			Dbpool:  testDB,
		}
		if err := cmd.notifications(); err != nil {
			t.Fatal(err)
		}
		out := sesh.String()
		for _, want := range []string{
			"connect tuns event for my-tun\r\n",
			"Tunnel ID: my-tun\r\n",
			"pico+ 1-week expiration notice\r\n",
			"Thanks for joining pico+!",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("output missing %q:\n%q", want, out)
			}
		}
		if strings.Contains(out, "<p>") || strings.Contains(out, "<br") {
			t.Errorf("output contains raw HTML:\n%q", out)
		}
	})

	t.Run("help lists notifications", func(t *testing.T) {
		sesh := &fakeSession{}
		cmd := &Cmd{Session: sesh}
		cmd.help()
		if !strings.Contains(sesh.String(), "notifications") {
			t.Fatalf("help missing notifications:\n%s", sesh.String())
		}
	})
}
