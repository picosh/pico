package shared

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/picosh/pico/pkg/db"
	"github.com/picosh/utils/pipe"
)

func TestPipeLogHandler(t *testing.T) {
	var drain bytes.Buffer
	info := &pipe.SSHClientInfo{KeyPassphrase: "test-passphrase"}
	logger := slog.New(pipeLogHandler(&drain)).With("connection", info)
	logger.Debug("SSH command arguments", "args", []string{"test-command-argument"})
	logger.Info("connected", "info", info, "service", "pico-ssh")

	output := drain.String()
	if !strings.Contains(output, `"msg":"connected"`) || !strings.Contains(output, `"service":"pico-ssh"`) {
		t.Fatalf("missing info record: %s", output)
	}
	for _, forbidden := range []string{"test-command-argument", "test-passphrase", `"connection"`, `"info"`} {
		if strings.Contains(output, forbidden) {
			t.Errorf("drain contains %q", forbidden)
		}
	}
}

func TestCreateLoggerDebug(t *testing.T) {
	defaultLogger := slog.Default()
	t.Cleanup(func() { slog.SetDefault(defaultLogger) })
	t.Setenv("PICO_DEBUG", "false")
	if CreateLogger("test", false).Enabled(t.Context(), slog.LevelDebug) {
		t.Fatal("debug logging must be opt-in")
	}
	t.Setenv("PICO_DEBUG", "true")
	if !CreateLogger("test", false).Enabled(t.Context(), slog.LevelDebug) {
		t.Fatal("PICO_DEBUG must enable local debug logging")
	}
}

func TestLogVisibleTo(t *testing.T) {
	admin := &db.User{Name: "root", ID: "admin-id"}
	target := &db.User{Name: "alice", ID: "alice-id"}
	for _, tc := range []struct {
		name   string
		record map[string]any
		viewer *db.User
		want   bool
	}{
		{"regular username", map[string]any{"user": "alice"}, target, true},
		{"regular user ID", map[string]any{"userId": "alice-id"}, target, true},
		{"Pico admin ID", map[string]any{"user": "alice", "adminId": "admin-id"}, admin, true},
		{"Pico target", map[string]any{"userId": "alice-id", "adminId": "admin-id"}, target, false},
		{"picd admin username", map[string]any{"user": "alice", "admin": "root"}, admin, true},
		{"picd target", map[string]any{"user": "alice", "admin": "root"}, target, false},
		{"hidden admin log", map[string]any{"admin": "root", "hidden": true}, admin, false},
		{"untagged", map[string]any{}, target, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := LogVisibleTo(tc.record, tc.viewer); got != tc.want {
				t.Errorf("LogVisibleTo = %v, want %v", got, tc.want)
			}
		})
	}
}
