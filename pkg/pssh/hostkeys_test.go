package pssh_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/picosh/pico/pkg/pssh"
	"golang.org/x/crypto/ssh"
)

type blobList struct {
	Blob []byte
	Rest []byte `ssh:"rest"`
}

func splitBlobs(t *testing.T, data []byte) [][]byte {
	t.Helper()
	var blobs [][]byte
	for len(data) > 0 {
		var next blobList
		if err := ssh.Unmarshal(data, &next); err != nil {
			t.Fatal(err)
		}
		blobs = append(blobs, next.Blob)
		data = next.Rest
	}
	return blobs
}

func joinBlobs(blobs ...[]byte) []byte {
	var data []byte
	for _, b := range blobs {
		data = append(data, ssh.Marshal(blobList{Blob: b})...)
	}
	return data
}

func newHostKeyServer(t *testing.T, hostKey string) *pssh.SSHServer {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	server, err := pssh.NewSSHServerWithConfig(ctx, slog.New(slog.DiscardHandler), "test", "127.0.0.1", "0", "", hostKey,
		func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
			return &ssh.Permissions{Extensions: map[string]string{}}, nil
		}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return server
}

// connectHostKeys returns the connection and the host keys announced on it.
func connectHostKeys(t *testing.T, server *pssh.SSHServer, config *ssh.ClientConfig) (ssh.Conn, [][]byte) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	go func() {
		if conn, err := listener.Accept(); err == nil {
			_ = server.HandleConn(conn)
		}
	}()

	tcp, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	config.User = "user"
	config.Auth = []ssh.AuthMethod{ssh.PublicKeys(GenerateKey().signer)}
	if config.HostKeyCallback == nil {
		config.HostKeyCallback = ssh.InsecureIgnoreHostKey()
	}
	conn, chans, reqs, err := ssh.NewClientConn(tcp, "", config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	go func() {
		for c := range chans {
			_ = c.Reject(ssh.Prohibited, "")
		}
	}()

	var announced [][]byte
	within(t, func() {
		req := <-reqs
		if req == nil || req.Type != "hostkeys-00@openssh.com" || req.WantReply {
			t.Errorf("first request = %+v", req)
			return
		}
		announced = splitBlobs(t, req.Payload)
	})
	go ssh.DiscardRequests(reqs)
	return conn, announced
}

func proveHostKeys(t *testing.T, conn ssh.Conn, keys ...[]byte) (bool, [][]byte) {
	t.Helper()
	var ok bool
	var sigs [][]byte
	within(t, func() {
		var payload []byte
		var err error
		ok, payload, err = conn.SendRequest("hostkeys-prove-00@openssh.com", true, joinBlobs(keys...))
		if err != nil {
			t.Error(err)
		}
		sigs = splitBlobs(t, payload)
	})
	return ok, sigs
}

func checkProof(t *testing.T, conn ssh.Conn, blob, sigBlob []byte) *ssh.Signature {
	t.Helper()
	key, err := ssh.ParsePublicKey(blob)
	if err != nil {
		t.Fatal(err)
	}
	var sig ssh.Signature
	if err := ssh.Unmarshal(sigBlob, &sig); err != nil {
		t.Fatal(err)
	}
	signed := joinBlobs([]byte("hostkeys-prove-00@openssh.com"), conn.SessionID(), blob)
	if err := key.Verify(signed, &sig); err != nil {
		t.Errorf("%s proof: %v", key.Type(), err)
	}
	return &sig
}

func TestHostKeys(t *testing.T) {
	hostKey := filepath.Join(t.TempDir(), "ssh_data", "host_key")
	conn, announced := connectHostKeys(t, newHostKeyServer(t, hostKey), &ssh.ClientConfig{})

	var types []string
	for _, blob := range announced {
		key, err := ssh.ParsePublicKey(blob)
		if err != nil {
			t.Fatal(err)
		}
		types = append(types, key.Type())
	}
	if want := []string{ssh.KeyAlgoED25519, ssh.KeyAlgoMLDSA44Ed25519}; !slices.Equal(types, want) {
		t.Fatalf("announced %q, want %q", types, want)
	}

	ok, sigs := proveHostKeys(t, conn, announced...)
	if !ok || len(sigs) != len(announced) {
		t.Fatalf("proof = %v with %d signatures", ok, len(sigs))
	}
	for i, blob := range announced {
		checkProof(t, conn, blob, sigs[i])
	}

	for name, keys := range map[string][][]byte{
		"none":     nil,
		"unknown":  {announced[0], GenerateKey().signer.PublicKey().Marshal()},
		"too many": {announced[0], announced[0], announced[0]},
	} {
		if ok, sigs := proveHostKeys(t, conn, keys...); ok || len(sigs) > 0 {
			t.Errorf("%s: proof = %v with %d signatures", name, ok, len(sigs))
		}
	}

	// A restart keeps the keys, and a client can ask for the new one.
	var used ssh.PublicKey
	_, again := connectHostKeys(t, newHostKeyServer(t, hostKey), &ssh.ClientConfig{
		HostKeyAlgorithms: []string{ssh.KeyAlgoMLDSA44Ed25519},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			used = key
			return nil
		},
	})
	if !slices.EqualFunc(again, announced, bytes.Equal) {
		t.Error("host keys changed after a restart")
	}
	if !bytes.Equal(used.Marshal(), announced[1]) {
		t.Errorf("handshake used a %s key", used.Type())
	}
}

func TestCompositeHostKeyType(t *testing.T) {
	dir := t.TempDir()
	hostKey := filepath.Join(dir, "host_key")
	newHostKeyServer(t, hostKey)

	other := filepath.Join(dir, "other")
	newHostKeyServer(t, other)
	if err := os.Rename(other, hostKey+"_mldsa44"); err != nil {
		t.Fatal(err)
	}

	_, err := pssh.NewSSHServerWithConfig(t.Context(), slog.New(slog.DiscardHandler), "test", "127.0.0.1", "0", "", hostKey, nil, nil, nil, nil)
	if err == nil {
		t.Fatal("an Ed25519 key in the composite key file was accepted")
	}
}

func TestRSAHostKeyProof(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	for algo, want := range map[string]string{
		ssh.KeyAlgoED25519:   ssh.KeyAlgoRSASHA512,
		ssh.KeyAlgoRSASHA256: ssh.KeyAlgoRSASHA256,
		ssh.KeyAlgoRSASHA512: ssh.KeyAlgoRSASHA512,
	} {
		server := newHostKeyServer(t, filepath.Join(t.TempDir(), "host_key"))
		server.Config.AddHostKey(signer)
		conn, _ := connectHostKeys(t, server, &ssh.ClientConfig{HostKeyAlgorithms: []string{algo}})
		blob := signer.PublicKey().Marshal()
		ok, sigs := proveHostKeys(t, conn, blob)
		if !ok || len(sigs) != 1 {
			t.Fatalf("%s: proof = %v with %d signatures", algo, ok, len(sigs))
		}
		if sig := checkProof(t, conn, blob, sigs[0]); sig.Format != want {
			t.Errorf("%s: proof signed with %s, want %s", algo, sig.Format, want)
		}
	}
}

func TestKeyExchanges(t *testing.T) {
	kexs := newHostKeyServer(t, filepath.Join(t.TempDir(), "host_key")).Config.KeyExchanges
	if len(kexs) == 0 || kexs[0] != ssh.KeyExchangeMLKEM768X25519 {
		t.Errorf("key exchanges = %q, want ML-KEM first", kexs)
	}
	if !slices.Contains(kexs, ssh.KeyExchangeCurve25519) || slices.Contains(kexs, ssh.InsecureKeyExchangeDH14SHA1) {
		t.Errorf("key exchanges = %q", kexs)
	}
}
