package publisher

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"os"
	"strings"
	"syscall"
)

func secret(path string, limit int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, errors.New("missing or unreadable secret")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0400 && info.Mode().Perm() != 0600 {
		return nil, errors.New("expected a 0400 or 0600 regular secret file")
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(b) == 0 || int64(len(b)) > limit {
		return nil, errors.New("invalid secret size")
	}
	return b, nil
}

func signingKey(path string) (ed25519.PrivateKey, error) {
	b, err := secret(path, ed25519.SeedSize)
	if err != nil || len(b) != ed25519.SeedSize {
		return nil, errors.New("signing requires a readable 32-byte seed with mode 0400 or 0600")
	}
	return ed25519.NewKeyFromSeed(b), nil
}

func credentials() (ed25519.PrivateKey, string, error) {
	key, err := signingKey("/run/secrets/signing_seed")
	if err != nil {
		return nil, "", err
	}
	der, err := x509.MarshalPKIXPublicKey(key.Public())
	block, rest := pem.Decode(pinned)
	if err != nil || block == nil || block.Type != "PUBLIC KEY" || len(rest) != 0 || !bytes.Equal(block.Bytes, der) {
		return nil, "", errors.New("signing seed does not match the embedded public key")
	}
	data, err := secret("/run/secrets/github_token", 4096)
	if err != nil {
		return nil, "", errors.New("publishing requires a readable GitHub token with mode 0400 or 0600")
	}
	token := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	if token == "" || strings.IndexFunc(token, func(r rune) bool { return r < '!' || r > '~' }) >= 0 {
		return nil, "", errors.New("invalid GitHub token format")
	}
	return key, token, nil
}

// Ready checks local credentials only. Repository permissions are evaluated by GitHub.
func Ready() error {
	_, _, err := credentials()
	return err
}
