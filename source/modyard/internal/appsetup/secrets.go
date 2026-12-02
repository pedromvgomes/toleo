package appsetup

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strconv"

	"golang.org/x/crypto/nacl/box"
)

const (
	// DefaultAppIDName is the name of the repository secret that holds the App's id.
	DefaultAppIDName = "MODYARD_APP_ID"
	// DefaultPrivateKeyName is the name of the repository secret that holds the App's
	// private key.
	DefaultPrivateKeyName = "MODYARD_APP_PRIVATE_KEY"
)

// SecretStore is the part of a GitHub client that stores repository Actions secrets.
type SecretStore interface {
	// RepoPublicKey returns the repository's Actions secrets public key and its ID.
	RepoPublicKey() (keyID, key string, err error)
	// SetRepoSecret stores a secret whose value is already sealed to the key keyID.
	SetRepoSecret(name, keyID string, sealed []byte) error
}

// SealSecret encrypts value to the repository public key, given as base64, the way
// GitHub opens Actions secrets: a libsodium sealed box, which only the holder of the
// matching private key can open. rand supplies the sealing's ephemeral key. Errors
// never carry value.
func SealSecret(publicKeyBase64 string, value []byte, rand io.Reader) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(publicKeyBase64)
	if err != nil {
		return nil, errors.New("seal secret: the repository public key is not valid base64")
	}
	var key [32]byte
	if len(raw) != len(key) {
		return nil, fmt.Errorf("seal secret: the repository public key is %d bytes, want %d", len(raw), len(key))
	}
	copy(key[:], raw)
	sealed, err := box.SealAnonymous(nil, value, &key, rand)
	if err != nil {
		return nil, errors.New("seal secret: encryption failed")
	}
	return sealed, nil
}

// StoreApp stores the App's id under appIDSecret and its private key under
// privateKeySecret as repository Actions secrets. It fetches the repository's public key
// once and seals both values to it. The private key only ever leaves memory sealed, and
// no error carries it.
func StoreApp(store SecretStore, app App, appIDSecret, privateKeySecret string, rand io.Reader) error {
	keyID, key, err := store.RepoPublicKey()
	if err != nil {
		return fmt.Errorf("fetch the repository public key: %w", err)
	}
	for _, s := range []struct {
		name  string
		value []byte
	}{
		{appIDSecret, []byte(strconv.FormatInt(app.ID, 10))},
		{privateKeySecret, app.PEM},
	} {
		sealed, err := SealSecret(key, s.value, rand)
		if err != nil {
			return fmt.Errorf("store secret %s: %w", s.name, err)
		}
		if err := store.SetRepoSecret(s.name, keyID, sealed); err != nil {
			return fmt.Errorf("store secret %s: %w", s.name, err)
		}
	}
	return nil
}
