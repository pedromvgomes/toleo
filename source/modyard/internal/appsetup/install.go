package appsetup

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/vipengele/modyard/internal/github"
)

const (
	// jwtBackdate is how far before now a JWT's iat is set, so a clock running slightly
	// ahead of GitHub's does not produce a token GitHub considers issued in the future.
	jwtBackdate = 60 * time.Second
	// jwtLifetime is how long after now a JWT expires. GitHub refuses a JWT whose
	// expiry is more than ten minutes out.
	jwtLifetime = 9 * time.Minute

	// pollInitial is the first wait between installation checks; each wait doubles up
	// to pollMax.
	pollInitial = 2 * time.Second
	pollMax     = 15 * time.Second
)

// errInvalidKey replaces the parser's error, which is not guaranteed to leave the key's
// bytes out of its message.
var errInvalidKey = errors.New("the GitHub App private key is not a valid PKCS#1 or PKCS#8 RSA key")

// AppJWT returns the RS256 JSON Web Token that authenticates as the GitHub App appID:
// issued 60 seconds before now, expiring 9 minutes after it, with the App id as its
// issuer. pemKey is the App's private key as PKCS#1 ("RSA PRIVATE KEY", as GitHub issues
// it) or PKCS#8 ("PRIVATE KEY") PEM. Errors never carry key material.
func AppJWT(appID int64, pemKey []byte, now time.Time) (string, error) {
	key, err := parseRSAKey(pemKey)
	if err != nil {
		return "", err
	}
	// The claims are two integers and a string, which always marshal.
	claims, _ := json.Marshal(struct {
		IssuedAt  int64  `json:"iat"`
		ExpiresAt int64  `json:"exp"`
		Issuer    string `json:"iss"`
	}{
		IssuedAt:  now.Add(-jwtBackdate).Unix(),
		ExpiresAt: now.Add(jwtLifetime).Unix(),
		Issuer:    strconv.FormatInt(appID, 10),
	})
	enc := base64.RawURLEncoding
	signed := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + enc.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signed))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("sign the GitHub App JWT: %w", err)
	}
	return signed + "." + enc.EncodeToString(sig), nil
}

func parseRSAKey(pemKey []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemKey)
	if block == nil {
		return nil, errors.New("the GitHub App private key is not PEM-encoded")
	}
	switch block.Type {
	case "RSA PRIVATE KEY":
		key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, errInvalidKey
		}
		return key, nil
	case "PRIVATE KEY":
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, errInvalidKey
		}
		rsaKey, ok := key.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("the GitHub App private key is not an RSA key")
		}
		return rsaKey, nil
	}
	return nil, fmt.Errorf("the GitHub App private key has unsupported PEM type %q", block.Type)
}

// Clock is the time source installation polling reads and waits on.
type Clock struct {
	Now func() time.Time
	// Sleep waits for d, returning ctx's error if ctx is done first.
	Sleep func(ctx context.Context, d time.Duration) error
}

// RealClock returns the Clock of the system's wall time.
func RealClock() Clock {
	return Clock{Now: time.Now, Sleep: sleep}
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Installer waits for a GitHub App to be installed on one repository.
type Installer struct {
	App  App
	Repo github.Repo
	// HTTP calls the REST API. Nil selects a client with a 30 second timeout.
	HTTP *http.Client
	// APIBase is the REST API root. Empty selects https://api.github.com.
	APIBase string
	// WebBase is the host of the installation page. Empty selects https://github.com.
	WebBase string
	// Clock times the polling. A nil Now or Sleep selects the system's.
	Clock Clock
	// Out receives the installation URL and progress messages. Nil discards them.
	Out io.Writer
	// Open shows the installation URL to the user. Nil means the URL is only printed.
	Open Opener
}

func (i Installer) out() io.Writer {
	if i.Out == nil {
		return io.Discard
	}
	return i.Out
}

func (i Installer) clock() Clock {
	c := i.Clock
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Sleep == nil {
		c.Sleep = sleep
	}
	return c
}

// InstallURL is the page where the user installs the App.
func (i Installer) InstallURL() string {
	return Flow{WebBase: i.WebBase}.webBase() + "/apps/" + url.PathEscape(i.App.Slug) + "/installations/new"
}

// WaitForInstallation shows the user the App's installation page, then asks GitHub,
// authenticated as the App, whether the App is installed on the repository. Checks wait
// 2 seconds at first, doubling up to 15, and the first that finds the installation
// returns it. GitHub answers not found until the user installs the App, so only that
// answer is retried; any other error is returned at once. When timeout passes without
// an installation the error names the installation page. Every check signs a fresh JWT,
// and neither the JWT nor the private key reaches an error or Out.
func (i Installer) WaitForInstallation(ctx context.Context, timeout time.Duration) (github.Installation, error) {
	installURL := i.InstallURL()
	out := i.out()
	_, _ = fmt.Fprintf(out, "Install the GitHub App %s on %s/%s: %s\n", i.App.Slug, i.Repo.Owner, i.Repo.Name, installURL)
	if i.Open != nil {
		if err := i.Open(installURL); err != nil {
			_, _ = fmt.Fprintf(out, "Could not open a browser (%v); open the URL above yourself.\n", err)
		}
	}
	_, _ = fmt.Fprintln(out, "Waiting for the installation...")

	clock := i.clock()
	deadline := clock.Now().Add(timeout)
	delay := pollInitial
	for {
		if err := ctx.Err(); err != nil {
			return github.Installation{}, err
		}
		jwt, err := AppJWT(i.App.ID, i.App.PEM, clock.Now())
		if err != nil {
			return github.Installation{}, err
		}
		inst, err := github.NewREST(i.Repo, jwt, i.HTTP, i.APIBase).RepoInstallation()
		if err == nil {
			_, _ = fmt.Fprintf(out, "Installed GitHub App %s on %s/%s.\n", i.App.Slug, i.Repo.Owner, i.Repo.Name)
			return *inst, nil
		}
		if !errors.Is(err, github.ErrNotFound) {
			return github.Installation{}, fmt.Errorf("check the GitHub App installation: %w", err)
		}
		remaining := deadline.Sub(clock.Now())
		if remaining <= 0 {
			return github.Installation{}, fmt.Errorf("the GitHub App %s was not installed on %s/%s within %s; install it at %s and run again",
				i.App.Slug, i.Repo.Owner, i.Repo.Name, timeout, installURL)
		}
		if err := clock.Sleep(ctx, min(delay, remaining)); err != nil {
			return github.Installation{}, err
		}
		delay = min(delay*2, pollMax)
	}
}
