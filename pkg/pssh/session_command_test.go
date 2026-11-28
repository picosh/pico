package pssh

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestSessionCommand(t *testing.T) {
	for command, want := range map[string]string{
		"shell":                 "shell",
		"pub my-topic -b=false": "pub",
		"pub \xff private-arg":  "pub",
		"\xff private-arg":      "/w==",
		"  ls  ":                "ls",
		"":                      "",
	} {
		if got := sessionCommand(command); got != want {
			t.Errorf("sessionCommand(%q) = %q, want %q", command, got, want)
		}
	}
}

func TestShellHandlerDebugLogsParsedArguments(t *testing.T) {
	var output bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug}))
	server := NewSSHServer(t.Context(), logger, &SSHServerConfig{
		Middleware: []SSHServerMiddleware{func(next SSHServerHandler) SSHServerHandler { return next }},
	})
	session := &SSHServerConnSession{
		SSHServerConn: &SSHServerConn{SSHServer: server, Logger: logger},
		Ctx:           t.Context(),
	}
	ok, _ := ShellHandler(&ssh.Request{
		Type:    "exec",
		Payload: ssh.Marshal(struct{ Command string }{Command: `acl site --acl "test password"`}),
	}, session)
	if !ok {
		t.Fatal("exec request was rejected")
	}
	if !strings.Contains(output.String(), `"level":"DEBUG"`) || !strings.Contains(output.String(), `"args":["acl","site","--acl","test password"]`) {
		t.Fatalf("missing parsed arguments in debug log: %s", &output)
	}
}
