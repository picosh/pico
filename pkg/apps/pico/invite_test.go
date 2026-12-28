package pico

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/picosh/pico/pkg/db"
	"github.com/picosh/pico/pkg/db/stub"
	"github.com/picosh/pico/pkg/pssh"
	"github.com/picosh/pico/pkg/shared"
	"golang.org/x/crypto/ssh"
)

type inviteDB struct {
	*certsDB
	mu            sync.Mutex
	features      map[string]*db.FeatureFlag
	invites       map[string]string // toUserID -> fromUserID
	activeInvites map[string]bool   // userID -> has active invite
}

func newInviteDB() *inviteDB {
	now := time.Now()
	expires := now.Add(time.Hour)
	return &inviteDB{
		certsDB: &certsDB{
			StubDB: stub.NewStubDB(slog.New(slog.DiscardHandler)),
			users: map[string]*db.User{
				"plus-id":    {ID: "plus-id", Name: "plususer", CreatedAt: &now},
				"invited-id": {ID: "invited-id", Name: "inviteduser", CreatedAt: &now},
				"plain-id":   {ID: "plain-id", Name: "plainuser", CreatedAt: &now},
				"target-id":  {ID: "target-id", Name: "newbie", CreatedAt: &now},
				"target2-id": {ID: "target2-id", Name: "second", CreatedAt: &now},
			},
		},
		features: map[string]*db.FeatureFlag{
			"plus-id:plus": {ID: "ff-plus", UserID: "plus-id", Name: "plus", ExpiresAt: &expires},
		},
		invites:       map[string]string{},
		activeInvites: map[string]bool{"invited-id": true},
	}
}

func (d *inviteDB) FindUserByName(name string) (*db.User, error) {
	lower := strings.ToLower(name)
	for _, u := range d.users {
		if u.Name == lower {
			user := *u
			return &user, nil
		}
	}
	return nil, sql.ErrNoRows
}

func (d *inviteDB) FindFeature(userID, name string) (*db.FeatureFlag, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if ff, ok := d.features[userID+":"+name]; ok {
		return ff, nil
	}
	return nil, sql.ErrNoRows
}

func (d *inviteDB) HasActiveInvite(userID string) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.activeInvites[userID], nil
}

func (d *inviteDB) FindWhoInvitedUser(toUserID string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	fromID, ok := d.invites[toUserID]
	if !ok {
		return "", sql.ErrNoRows
	}
	return d.users[fromID].Name, nil
}

func (d *inviteDB) InviteUser(fromUserID, toUserID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	ff := d.features[fromUserID+":plus"]
	canInvite := (ff != nil && ff.IsValid()) || d.activeInvites[fromUserID]
	if !canInvite {
		return fmt.Errorf("must have valid pico+ membership or an active invite from someone")
	}
	if _, exists := d.invites[toUserID]; exists {
		return fmt.Errorf("user has already been invited")
	}
	d.invites[toUserID] = fromUserID
	d.activeInvites[toUserID] = true
	return nil
}

func runInviteCmd(dbpool *inviteDB, actor *db.User, scopes shared.Scopes, logBuf *bytes.Buffer, args ...string) (string, error) {
	out := &fakeSession{}
	var logger *slog.Logger
	if logBuf != nil {
		logger = slog.New(slog.NewJSONHandler(logBuf, nil))
	} else {
		logger = slog.New(slog.DiscardHandler)
	}
	cmd := &Cmd{
		User:    actor,
		Session: out,
		Log:     logger,
		Dbpool:  dbpool,
		Scopes:  scopes,
	}
	err := cmd.invite(args)
	return out.String(), err
}

func TestInviteCommand(t *testing.T) {
	t.Run("dry run does not persist", func(t *testing.T) {
		idb := newInviteDB()
		out, err := runInviteCmd(idb, idb.users["plus-id"], nil, nil, "newbie")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(idb.invites) != 0 {
			t.Fatalf("dry run wrote invites: %+v", idb.invites)
		}
		if !strings.Contains(out, "inviting newbie") || !strings.Contains(out, "--write") {
			t.Errorf("unexpected output: %q", out)
		}
	})

	t.Run("write persists and logs invitee", func(t *testing.T) {
		idb := newInviteDB()
		var logs bytes.Buffer
		out, err := runInviteCmd(idb, idb.users["plus-id"], nil, &logs, "NEWBIE", "--write")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := idb.invites["target-id"]; got != "plus-id" {
			t.Fatalf("invite from = %q, want plus-id", got)
		}
		if !strings.Contains(out, "invited newbie") || strings.Contains(out, "NOTICE") {
			t.Errorf("unexpected output: %q", out)
		}

		var rec map[string]any
		if err := json.Unmarshal(bytes.TrimSpace(logs.Bytes()), &rec); err != nil {
			t.Fatalf("parse log %q: %v", logs.String(), err)
		}
		if rec["msg"] != "invited user" || rec["invitee"] != "newbie" || rec["inviteeId"] != "target-id" {
			t.Errorf("unexpected log record: %v", rec)
		}
	})

	t.Run("write flag before username", func(t *testing.T) {
		idb := newInviteDB()
		out, err := runInviteCmd(idb, idb.users["invited-id"], nil, nil, "--write", "second")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := idb.invites["target2-id"]; got != "invited-id" {
			t.Fatalf("invite from = %q, want invited-id", got)
		}
		if !strings.Contains(out, "invited second") {
			t.Errorf("unexpected output: %q", out)
		}
	})

	t.Run("already invited fails on dry run and write", func(t *testing.T) {
		idb := newInviteDB()
		idb.invites["target-id"] = "plus-id"
		for _, args := range [][]string{{"newbie"}, {"newbie", "--write"}} {
			if _, err := runInviteCmd(idb, idb.users["plus-id"], nil, nil, args...); err == nil || !strings.Contains(err.Error(), "already been invited") {
				t.Errorf("invite %v err = %v, want already been invited", args, err)
			}
		}
	})

	t.Run("unauthorized inviter fails on dry run and write", func(t *testing.T) {
		idb := newInviteDB()
		for _, args := range [][]string{{"newbie"}, {"newbie", "--write"}, {"nobody"}} {
			if _, err := runInviteCmd(idb, idb.users["plain-id"], nil, nil, args...); err == nil || !strings.Contains(err.Error(), "pico+ membership") {
				t.Errorf("invite %v err = %v, want authorization error", args, err)
			}
		}
		if len(idb.invites) != 0 {
			t.Fatalf("unauthorized user wrote invites: %+v", idb.invites)
		}
	})

	t.Run("unknown user returns not found", func(t *testing.T) {
		idb := newInviteDB()
		for _, args := range [][]string{{"nobody"}, {"nobody", "--write"}} {
			if _, err := runInviteCmd(idb, idb.users["plus-id"], nil, nil, args...); err == nil || !strings.Contains(err.Error(), "pico user not found") {
				t.Errorf("invite %v err = %v, want pico user not found", args, err)
			}
		}
	})

	t.Run("bad args", func(t *testing.T) {
		idb := newInviteDB()
		cases := [][]string{
			nil,
			{"--write"},
			{"   "},
			{"newbie", "second"},
			{"newbie", "--wrote"},
		}
		for _, args := range cases {
			if _, err := runInviteCmd(idb, idb.users["plus-id"], nil, nil, args...); err == nil {
				t.Errorf("invite %v unexpectedly succeeded", args)
			}
		}
	})

	t.Run("scoped connection rejected", func(t *testing.T) {
		idb := newInviteDB()
		for _, scopes := range []shared.Scopes{{}, {{Role: "read"}}} {
			if _, err := runInviteCmd(idb, idb.users["plus-id"], scopes, nil, "newbie", "--write"); !errors.Is(err, fs.ErrPermission) {
				t.Errorf("scopes %v err = %v, want ErrPermission", scopes, err)
			}
		}
		if len(idb.invites) != 0 {
			t.Fatalf("scoped connection wrote invites: %+v", idb.invites)
		}
	})
}

func TestInviteOverSSH(t *testing.T) {
	idb := newInviteDB()
	plusKey := newSigner(t)
	idb.keys = []*db.PublicKey{
		{ID: "k-plus", UserID: "plus-id", Name: "plus-key", Key: shared.KeyForKeyText(plusKey.PublicKey())},
	}

	logger := slog.New(slog.DiscardHandler)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	auth := shared.NewSshAuthHandler(idb, logger, "pico")
	server, err := pssh.NewSSHServerWithConfig(ctx, logger, "pico", "127.0.0.1", "0", "", filepath.Join(t.TempDir(), "host_key"),
		auth.OpenPubkeyAuthHandler,
		[]pssh.SSHServerMiddleware{
			Middleware(&CliHandler{DBPool: idb, Logger: logger}),
			pssh.LogMiddleware(NewUploadHandler(idb, &Config{}), idb),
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

	run := func(command string) (string, error) {
		client, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{
			User:            "plususer",
			Auth:            []ssh.AuthMethod{ssh.PublicKeys(plusKey)},
			HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		})
		if err != nil {
			return "", err
		}
		defer func() { _ = client.Close() }()
		session, err := client.NewSession()
		if err != nil {
			return "", err
		}
		out, err := session.CombinedOutput(command)
		if missing := (*ssh.ExitMissingError)(nil); errors.As(err, &missing) {
			err = nil
		}
		return string(out), err
	}

	if out, err := run("help"); err != nil || !strings.Contains(out, "invite") {
		t.Fatalf("help = %q, %v", out, err)
	}
	if out, err := run("invite"); err == nil || !strings.Contains(out, "invite <username> [--write]") {
		t.Fatalf("invite without args = %q, %v", out, err)
	}
	if out, err := run("invite newbie"); err != nil || !strings.Contains(out, "--write") || len(idb.invites) != 0 {
		t.Fatalf("invite dry run = %q, %v, invites=%+v", out, err, idb.invites)
	}
	if out, err := run("invite newbie --write"); err != nil || !strings.Contains(out, "invited newbie") || idb.invites["target-id"] != "plus-id" {
		t.Fatalf("invite --write = %q, %v, invites=%+v", out, err, idb.invites)
	}
}
