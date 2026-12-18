package pssh

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"slices"

	"golang.org/x/crypto/ssh"
)

const (
	hostKeysRequest      = "hostkeys-00@openssh.com"
	hostKeysProveRequest = "hostkeys-prove-00@openssh.com"

	// compositeKeySuffix names the post-quantum host key kept next to the
	// configured one.
	compositeKeySuffix = "_mldsa44"
)

// AddHostKey adds a host key, replacing one of the same type, and announces it
// to clients so they can learn it before an older key is retired.
func (c *SSHServerConfig) AddHostKey(key ssh.Signer) {
	c.ServerConfig.AddHostKey(key)

	keyType := key.PublicKey().Type()
	c.hostKeys = slices.DeleteFunc(c.hostKeys, func(k ssh.Signer) bool {
		return k.PublicKey().Type() == keyType
	})
	c.hostKeys = append(c.hostKeys, key)
}

func (c *SSHServerConfig) hostKey(blob []byte) ssh.Signer {
	for _, k := range c.hostKeys {
		if bytes.Equal(k.PublicKey().Marshal(), blob) {
			return k
		}
	}
	return nil
}

type hostKeyBlob struct {
	Blob []byte
	Rest []byte `ssh:"rest"`
}

// announceHostKeys lists every host key, and a client that updates its
// known_hosts asks for proof of the ones it doesn't have.
func (sc *SSHServerConn) announceHostKeys() error {
	var payload []byte
	for _, k := range sc.SSHServer.Config.hostKeys {
		payload = append(payload, ssh.Marshal(hostKeyBlob{Blob: k.PublicKey().Marshal()})...)
	}
	if len(payload) == 0 {
		return nil
	}
	_, _, err := sc.Conn.SendRequest(hostKeysRequest, false, payload)
	return err
}

// HostKeysProveHandler is the default hostkeys-prove-00@openssh.com handler. It
// signs the session with each host key the client names.
func HostKeysProveHandler(req *ssh.Request, sc *SSHServerConn) (bool, []byte) {
	config := sc.SSHServer.Config
	var reply []byte
	rest := req.Payload
	for n := 0; len(rest) > 0; n++ {
		var next hostKeyBlob
		if n == len(config.hostKeys) || ssh.Unmarshal(rest, &next) != nil {
			return false, nil
		}
		rest = next.Rest

		key := config.hostKey(next.Blob)
		if key == nil {
			return false, nil
		}
		sig, err := signHostKeyProof(key, sc.Conn)
		if err != nil {
			sc.Logger.Error("sign host key proof", "type", key.PublicKey().Type(), "err", err)
			return false, nil
		}
		reply = append(reply, ssh.Marshal(hostKeyBlob{Blob: ssh.Marshal(sig)})...)
	}
	return len(reply) > 0, reply
}

func signHostKeyProof(key ssh.Signer, conn *ssh.ServerConn) (*ssh.Signature, error) {
	data := ssh.Marshal(struct {
		Request   string
		SessionID []byte
		HostKey   []byte
	}{hostKeysProveRequest, conn.SessionID(), key.PublicKey().Marshal()})

	// Sign uses SHA-1 for RSA keys. OpenSSH wants the algorithm from the key
	// exchange if that was RSA.
	if signer, ok := key.(ssh.AlgorithmSigner); ok && key.PublicKey().Type() == ssh.KeyAlgoRSA {
		algo := negotiatedAlgorithms(conn).HostKey
		if algo != ssh.KeyAlgoRSASHA256 {
			algo = ssh.KeyAlgoRSASHA512
		}
		return signer.SignWithAlgorithm(rand.Reader, data, algo)
	}
	return key.Sign(rand.Reader, data)
}

func negotiatedAlgorithms(conn *ssh.ServerConn) ssh.NegotiatedAlgorithms {
	if c, ok := conn.Conn.(ssh.AlgorithmsConnMetadata); ok {
		return c.Algorithms()
	}
	return ssh.NegotiatedAlgorithms{}
}

func generateEd25519Key() (crypto.Signer, error) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	return key, err
}

func generateCompositeKey() (crypto.Signer, error) {
	return ssh.GenerateCompositeKey(ssh.KeyAlgoMLDSA44Ed25519)
}

// loadHostKey reads the private key in file, generating it if there is none.
func loadHostKey(logger *slog.Logger, file string, generate func() (crypto.Signer, error)) (ssh.Signer, error) {
	pemBytes, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		logger.Info("generating new host key", "file", file)
		pemBytes, err = createHostKey(file, generate)
	}
	if err != nil {
		return nil, fmt.Errorf("host key %s: %w", file, err)
	}

	signer, err := ssh.ParsePrivateKey(pemBytes)
	if err != nil {
		return nil, fmt.Errorf("parse host key %s: %w", file, err)
	}
	return signer, nil
}

func createHostKey(file string, generate func() (crypto.Signer, error)) ([]byte, error) {
	key, err := generate()
	if err != nil {
		return nil, err
	}
	block, err := ssh.MarshalPrivateKey(key, "")
	if err != nil {
		return nil, err
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		return nil, err
	}

	if err := os.MkdirAll(path.Dir(file), 0700); err != nil {
		return nil, err
	}
	pemBytes := pem.EncodeToMemory(block)
	if err := os.WriteFile(file, pemBytes, 0600); err != nil {
		return nil, err
	}
	return pemBytes, os.WriteFile(file+".pub", ssh.MarshalAuthorizedKey(signer.PublicKey()), 0600)
}
