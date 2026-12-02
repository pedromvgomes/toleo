package appsetup

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"golang.org/x/crypto/nacl/box"
)

// repoKey returns a repository key pair, the public half as GitHub reports it.
func repoKey(t *testing.T) (pub string, pubKey, privKey *[32]byte) {
	t.Helper()
	pubKey, privKey, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(pubKey[:]), pubKey, privKey
}

func TestSealSecretOpensWithTheRepositoryPrivateKey(t *testing.T) {
	pub, pubKey, privKey := repoKey(t)
	sealed, err := SealSecret(pub, []byte("the value"), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := box.OpenAnonymous(nil, sealed, pubKey, privKey)
	if !ok || string(got) != "the value" {
		t.Errorf("opened = %q, %v", got, ok)
	}
}

func TestSealSecretRejectsABadPublicKey(t *testing.T) {
	short := base64.StdEncoding.EncodeToString([]byte("short"))
	for name, key := range map[string]string{"base64": "%%%", "length": short} {
		_, err := SealSecret(key, []byte("s3cret-value"), rand.Reader)
		if err == nil || strings.Contains(err.Error(), "s3cret-value") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestSealSecretFailsWithoutEntropy(t *testing.T) {
	pub, _, _ := repoKey(t)
	_, err := SealSecret(pub, []byte("s3cret-value"), errReader{})
	if err == nil || strings.Contains(err.Error(), "s3cret-value") || strings.Contains(err.Error(), "entropy") {
		t.Errorf("err = %v", err)
	}
}

type fakeStore struct {
	keyID, key string
	keyErr     error
	setErr     error
	keyCalls   int
	set        map[string][]byte
	setKeyIDs  map[string]string
}

func (f *fakeStore) RepoPublicKey() (string, string, error) {
	f.keyCalls++
	return f.keyID, f.key, f.keyErr
}

func (f *fakeStore) SetRepoSecret(name, keyID string, sealed []byte) error {
	if f.setErr != nil {
		return f.setErr
	}
	if f.set == nil {
		f.set, f.setKeyIDs = map[string][]byte{}, map[string]string{}
	}
	f.set[name], f.setKeyIDs[name] = sealed, keyID
	return nil
}

func TestStoreAppPutsBothSecretsSealed(t *testing.T) {
	pub, pubKey, privKey := repoKey(t)
	store := &fakeStore{keyID: "key-1", key: pub}
	app := App{ID: 4242, Slug: "modyard-x", PEM: pkcs1PEM()}
	if err := StoreApp(store, app, DefaultAppIDSecret, DefaultPrivateKeySecret, rand.Reader); err != nil {
		t.Fatal(err)
	}
	if store.keyCalls != 1 {
		t.Errorf("public key fetched %d times", store.keyCalls)
	}
	want := map[string][]byte{DefaultAppIDSecret: []byte("4242"), DefaultPrivateKeySecret: app.PEM}
	if len(store.set) != len(want) {
		t.Fatalf("secrets = %v", store.set)
	}
	for name, value := range want {
		got, ok := box.OpenAnonymous(nil, store.set[name], pubKey, privKey)
		if !ok || !bytes.Equal(got, value) {
			t.Errorf("%s opens to %q, %v", name, got, ok)
		}
		if store.setKeyIDs[name] != "key-1" {
			t.Errorf("%s key id = %q", name, store.setKeyIDs[name])
		}
		if bytes.Contains(store.set[name], value) {
			t.Errorf("%s is not sealed", name)
		}
	}
}

func TestStoreAppFailuresNeverCarryThePrivateKey(t *testing.T) {
	pub, _, _ := repoKey(t)
	app := App{ID: 1, Slug: "s", PEM: pkcs1PEM()}
	tests := map[string]struct {
		store *fakeStore
	}{
		"public key": {store: &fakeStore{keyErr: errors.New("boom")}},
		"bad key":    {store: &fakeStore{keyID: "k", key: "%%%"}},
		"set secret": {store: &fakeStore{keyID: "k", key: pub, setErr: errors.New("boom")}},
	}
	for name, tt := range tests {
		err := StoreApp(tt.store, app, DefaultAppIDSecret, DefaultPrivateKeySecret, rand.Reader)
		if err == nil {
			t.Errorf("%s: no error", name)
			continue
		}
		if strings.Contains(err.Error(), "PRIVATE KEY") || strings.Contains(err.Error(), string(app.PEM[30:60])) {
			t.Errorf("%s: error carries the key: %v", name, err)
		}
	}
}
