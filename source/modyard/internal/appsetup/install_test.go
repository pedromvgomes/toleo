package appsetup

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vipengele/modyard/internal/github"
)

// testKey is an RSA key generated for the test run; no key material is checked in.
var testKey = sync.OnceValue(func() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
})

func pkcs1PEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(testKey())})
}

func pkcs8PEM(t *testing.T, key any) []byte {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

var epoch = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// verifyJWT checks token's RS256 signature against the test key and returns its header
// and claims.
func verifyJWT(t *testing.T, token string) (header, claims map[string]any) {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("token has %d parts", len(parts))
	}
	enc := base64.RawURLEncoding
	sig, err := enc.DecodeString(parts[2])
	if err != nil {
		t.Fatalf("signature: %v", err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&testKey().PublicKey, crypto.SHA256, digest[:], sig); err != nil {
		t.Fatalf("signature does not verify: %v", err)
	}
	decode := func(s string) map[string]any {
		raw, err := enc.DecodeString(s)
		if err != nil {
			t.Fatalf("segment %q: %v", s, err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("segment %s: %v", raw, err)
		}
		return m
	}
	return decode(parts[0]), decode(parts[1])
}

func TestAppJWT(t *testing.T) {
	for name, key := range map[string][]byte{"pkcs1": pkcs1PEM(), "pkcs8": pkcs8PEM(t, testKey())} {
		t.Run(name, func(t *testing.T) {
			token, err := AppJWT(4242, key, epoch)
			if err != nil {
				t.Fatal(err)
			}
			if strings.ContainsAny(token, "=+/") {
				t.Errorf("token is not unpadded base64url: %s", token)
			}
			header, claims := verifyJWT(t, token)
			if want := map[string]any{"alg": "RS256", "typ": "JWT"}; !reflect.DeepEqual(header, want) {
				t.Errorf("header = %v, want %v", header, want)
			}
			want := map[string]any{
				"iss": "4242",
				"iat": float64(epoch.Add(-60 * time.Second).Unix()),
				"exp": float64(epoch.Add(9 * time.Minute).Unix()),
			}
			if !reflect.DeepEqual(claims, want) {
				t.Errorf("claims = %v, want %v", claims, want)
			}
		})
	}
}

// smallKeyPEM returns a 512-bit RSA key, which parses but which crypto/rsa refuses to
// sign with.
func smallKeyPEM(t *testing.T) []byte {
	t.Helper()
	one := big.NewInt(1)
	for {
		p, err := rand.Prime(rand.Reader, 256)
		if err != nil {
			t.Fatal(err)
		}
		q, err := rand.Prime(rand.Reader, 256)
		if err != nil {
			t.Fatal(err)
		}
		phi := new(big.Int).Mul(new(big.Int).Sub(p, one), new(big.Int).Sub(q, one))
		d := new(big.Int).ModInverse(big.NewInt(65537), phi)
		if p.Cmp(q) == 0 || d == nil {
			continue
		}
		key := &rsa.PrivateKey{PublicKey: rsa.PublicKey{N: new(big.Int).Mul(p, q), E: 65537}, D: d, Primes: []*big.Int{p, q}}
		key.Precompute()
		return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	}
}

func TestAppJWTRejectsKeys(t *testing.T) {
	_, edKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	garbage := []byte("TEST-ONLY-NOT-A-KEY")
	tests := []struct {
		name string
		key  []byte
		text string
	}{
		{"not pem", []byte(testPEM), "not PEM-encoded"},
		{"bad pkcs1", pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: garbage}), "not a valid PKCS#1 or PKCS#8 RSA key"},
		{"bad pkcs8", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: garbage}), "not a valid PKCS#1 or PKCS#8 RSA key"},
		{"not rsa", pkcs8PEM(t, edKey), "not an RSA key"},
		{"unsupported type", pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: garbage}), `unsupported PEM type "EC PRIVATE KEY"`},
		{"too small to sign", smallKeyPEM(t), "sign the GitHub App JWT"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			token, err := AppJWT(1, tt.key, epoch)
			if token != "" || err == nil || !strings.Contains(err.Error(), tt.text) {
				t.Fatalf("got %q, %v; want error containing %q", token, err, tt.text)
			}
			for _, secret := range []string{testPEM, string(garbage), string(tt.key)} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error %q carries key material", err)
				}
			}
		})
	}
}

func TestRealClock(t *testing.T) {
	c := RealClock()
	if before, now := time.Now(), c.Now(); now.Before(before) {
		t.Errorf("Now = %v, before %v", now, before)
	}
	if err := c.Sleep(context.Background(), time.Nanosecond); err != nil {
		t.Errorf("Sleep = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Sleep(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Errorf("Sleep on a cancelled context = %v", err)
	}
}

// fakeClock advances only when slept on, and records every wait.
type fakeClock struct {
	now   time.Time
	waits []time.Duration
	// sleepErr, when set, is returned by Sleep without advancing.
	sleepErr error
}

func (f *fakeClock) clock() Clock {
	return Clock{
		Now: func() time.Time { return f.now },
		Sleep: func(_ context.Context, d time.Duration) error {
			if f.sleepErr != nil {
				return f.sleepErr
			}
			f.waits = append(f.waits, d)
			f.now = f.now.Add(d)
			return nil
		},
	}
}

// installAPI answers GET /repos/own/rep/installation with the status the respond function
// picks for the nth call, and records the bearer token of each call.
type installAPI struct {
	srv    *httptest.Server
	tokens []string
	paths  []string
}

func newInstallAPI(t *testing.T, respond func(n int) (int, string)) *installAPI {
	t.Helper()
	api := &installAPI{}
	api.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.tokens = append(api.tokens, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		api.paths = append(api.paths, r.Method+" "+r.URL.Path)
		status, body := respond(len(api.tokens))
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(api.srv.Close)
	return api
}

const installed = `{"id":99,"app_id":4242,"app_slug":"modyard-rep"}`

func notFoundUntil(n int) func(int) (int, string) {
	return func(call int) (int, string) {
		if call < n {
			return http.StatusNotFound, `{"message":"Not Found"}`
		}
		return http.StatusOK, installed
	}
}

func installer(api *installAPI, fc *fakeClock, out io.Writer) Installer {
	return Installer{
		App:     App{ID: 4242, Slug: "modyard-rep", PEM: pkcs1PEM()},
		Repo:    github.Repo{Owner: "own", Name: "rep"},
		HTTP:    api.srv.Client(),
		APIBase: api.srv.URL + "/",
		WebBase: "https://ghe.example/",
		Clock:   fc.clock(),
		Out:     out,
	}
}

const wantInstallURL = "https://ghe.example/apps/modyard-rep/installations/new"

// checkNoSecrets fails when any token the API saw, or the private key, appears in texts.
func checkNoSecrets(t *testing.T, api *installAPI, texts ...string) {
	t.Helper()
	secrets := append([]string{string(pkcs1PEM()), "PRIVATE KEY"}, api.tokens...)
	for _, text := range texts {
		for _, secret := range secrets {
			if secret != "" && strings.Contains(text, secret) {
				t.Errorf("%q carries a secret", text)
			}
		}
	}
}

func TestWaitForInstallationStopsOnFirstSuccess(t *testing.T) {
	api := newInstallAPI(t, notFoundUntil(4))
	fc := &fakeClock{now: epoch}
	var out strings.Builder
	var opened []string
	i := installer(api, fc, &out)
	i.Open = func(u string) error { opened = append(opened, u); return nil }

	got, err := i.WaitForInstallation(context.Background(), 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if want := (github.Installation{ID: 99, AppID: 4242, AppSlug: "modyard-rep"}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if len(api.tokens) != 4 {
		t.Errorf("polled %d times, want 4", len(api.tokens))
	}
	for _, p := range api.paths {
		if p != "GET /repos/own/rep/installation" {
			t.Errorf("request %q", p)
		}
	}
	if want := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second}; !reflect.DeepEqual(fc.waits, want) {
		t.Errorf("waits = %v, want %v", fc.waits, want)
	}
	// Every poll signs its own JWT, issued at the clock's time for that poll.
	at := epoch
	for n, token := range api.tokens {
		_, claims := verifyJWT(t, token)
		if claims["iss"] != "4242" || claims["iat"] != float64(at.Add(-time.Minute).Unix()) {
			t.Errorf("poll %d claims = %v", n+1, claims)
		}
		if n < len(fc.waits) {
			at = at.Add(fc.waits[n])
		}
	}
	if !reflect.DeepEqual(opened, []string{wantInstallURL}) {
		t.Errorf("opened %v", opened)
	}
	for _, want := range []string{"Install the GitHub App modyard-rep on own/rep: " + wantInstallURL, "Installed GitHub App modyard-rep on own/rep."} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output %q lacks %q", out.String(), want)
		}
	}
	checkNoSecrets(t, api, out.String())
}

func TestWaitForInstallationTimesOut(t *testing.T) {
	api := newInstallAPI(t, notFoundUntil(1000))
	fc := &fakeClock{now: epoch}
	var out strings.Builder
	_, err := installer(api, fc, &out).WaitForInstallation(context.Background(), time.Minute)
	want := "the GitHub App modyard-rep was not installed on own/rep within 1m0s; install it at " + wantInstallURL + " and run again"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	wantWaits := []time.Duration{2, 4, 8, 15, 15, 15, 1}
	for n := range wantWaits {
		wantWaits[n] *= time.Second
	}
	if !reflect.DeepEqual(fc.waits, wantWaits) {
		t.Errorf("waits = %v, want %v", fc.waits, wantWaits)
	}
	if len(api.tokens) != len(wantWaits)+1 {
		t.Errorf("polled %d times, want %d", len(api.tokens), len(wantWaits)+1)
	}
	if !fc.now.Equal(epoch.Add(time.Minute)) {
		t.Errorf("stopped at %v, want the deadline", fc.now)
	}
	checkNoSecrets(t, api, out.String(), err.Error())
}

func TestWaitForInstallationAbortsOnOtherErrors(t *testing.T) {
	tests := []struct {
		name   string
		status int
		is     error
	}{
		{"unauthorized", http.StatusUnauthorized, github.ErrUnauthorized},
		{"server error", http.StatusInternalServerError, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newInstallAPI(t, func(call int) (int, string) {
				if call == 1 {
					return http.StatusNotFound, `{"message":"Not Found"}`
				}
				return tt.status, `{"message":"nope"}`
			})
			fc := &fakeClock{now: epoch}
			var out strings.Builder
			_, err := installer(api, fc, &out).WaitForInstallation(context.Background(), time.Hour)
			if err == nil || !strings.HasPrefix(err.Error(), "check the GitHub App installation: ") {
				t.Fatalf("err = %v", err)
			}
			if tt.is != nil && !errors.Is(err, tt.is) {
				t.Errorf("err = %v, want %v", err, tt.is)
			}
			if len(api.tokens) != 2 || len(fc.waits) != 1 {
				t.Errorf("polled %d times and waited %v", len(api.tokens), fc.waits)
			}
			checkNoSecrets(t, api, out.String(), err.Error())
		})
	}
}

func TestWaitForInstallationAbortsOnRateLimit(t *testing.T) {
	api := newInstallAPI(t, func(int) (int, string) { return http.StatusTooManyRequests, `{"message":"slow down"}` })
	fc := &fakeClock{now: epoch}
	_, err := installer(api, fc, nil).WaitForInstallation(context.Background(), time.Hour)
	var rl *github.RateLimitError
	if !errors.As(err, &rl) {
		t.Fatalf("err = %v, want a rate limit error", err)
	}
	if len(api.tokens) != 1 {
		t.Errorf("polled %d times", len(api.tokens))
	}
	checkNoSecrets(t, api, err.Error())
}

func TestWaitForInstallationOpenFailureIsNotFatal(t *testing.T) {
	api := newInstallAPI(t, notFoundUntil(1))
	var out strings.Builder
	i := installer(api, &fakeClock{now: epoch}, &out)
	i.Open = func(string) error { return errors.New("no display") }
	if _, err := i.WaitForInstallation(context.Background(), time.Minute); err != nil {
		t.Fatal(err)
	}
	if want := "Could not open a browser (no display); open the URL above yourself."; !strings.Contains(out.String(), want) {
		t.Errorf("output %q lacks %q", out.String(), want)
	}
}

func TestWaitForInstallationCancelled(t *testing.T) {
	t.Run("before polling", func(t *testing.T) {
		api := newInstallAPI(t, notFoundUntil(1))
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := installer(api, &fakeClock{now: epoch}, nil).WaitForInstallation(ctx, time.Minute)
		if !errors.Is(err, context.Canceled) || len(api.tokens) != 0 {
			t.Errorf("err = %v after %d polls", err, len(api.tokens))
		}
	})
	t.Run("while waiting", func(t *testing.T) {
		api := newInstallAPI(t, notFoundUntil(1000))
		fc := &fakeClock{now: epoch, sleepErr: context.Canceled}
		_, err := installer(api, fc, nil).WaitForInstallation(context.Background(), time.Minute)
		if !errors.Is(err, context.Canceled) || len(api.tokens) != 1 {
			t.Errorf("err = %v after %d polls", err, len(api.tokens))
		}
	})
}

func TestWaitForInstallationInvalidKey(t *testing.T) {
	api := newInstallAPI(t, notFoundUntil(1))
	i := installer(api, &fakeClock{now: epoch}, nil)
	i.App.PEM = []byte(testPEM)
	_, err := i.WaitForInstallation(context.Background(), time.Minute)
	if err == nil || !strings.Contains(err.Error(), "not PEM-encoded") || strings.Contains(err.Error(), testPEM) {
		t.Errorf("err = %v", err)
	}
	if len(api.tokens) != 0 {
		t.Errorf("polled %d times", len(api.tokens))
	}
}

func TestInstallerDefaults(t *testing.T) {
	api := newInstallAPI(t, notFoundUntil(1))
	i := Installer{
		App:     App{ID: 4242, Slug: "modyard-rep", PEM: pkcs1PEM()},
		Repo:    github.Repo{Owner: "own", Name: "rep"},
		APIBase: api.srv.URL,
	}
	if got := i.InstallURL(); got != "https://github.com/apps/modyard-rep/installations/new" {
		t.Errorf("InstallURL = %q", got)
	}
	if _, err := i.WaitForInstallation(context.Background(), time.Minute); err != nil {
		t.Fatal(err)
	}
	c := i.clock()
	if c.Now == nil || c.Sleep == nil {
		t.Error("zero Clock does not select the system clock")
	}
}
