package typescript

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/output"
)

// DefaultRegistry is the registry a package is looked up on when its
// package.json names none.
const DefaultRegistry = "https://registry.npmjs.org"

// tokenEnv is the environment variable whose value is sent to a registry as a
// bearer token.
const tokenEnv = "NPM_TOKEN"

// maxMetadata bounds how much of a registry's answer is read.
const maxMetadata = 8 << 20

// registryOf returns the registry a package is published to: the
// publishConfig.registry of its package.json, else [DefaultRegistry], without
// a trailing slash.
func registryOf(t language.Target) (string, error) {
	m, err := readManifest(t.FS, t.Dir)
	if err != nil {
		return "", &output.Error{Code: language.CodeVerify, Message: fmt.Sprintf("read the manifest of %s: %v", t.Name, err)}
	}
	registry := DefaultRegistry
	if pc, ok := lookup(m.top, "publishConfig"); ok {
		if e, ok := lookup(members(m.data, pc.val.start), "registry"); ok {
			if r, ok := stringValue(m.data, e.val); ok && r != "" {
				registry = r
			}
		}
	}
	return strings.TrimRight(registry, "/"), nil
}

// tokenAllowed reports whether a bearer token may be sent to registry: only
// over https, or to a loopback host, so a token never crosses the network in
// the clear.
func tokenAllowed(registry string) bool {
	u, err := url.Parse(registry)
	if err != nil {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return host == "localhost"
}

// metadata is the part of a registry's answer for one version that Verify
// reads.
type metadata struct {
	GitHead string `json:"gitHead"`
}

// Verify proves that every package distributed through a registry is on it
// and was built from the release commit. Each is looked up with
// GET <registry>/<name>/<version>, the registry being the publishConfig.registry
// of the package's package.json, else [DefaultRegistry]. NPM_TOKEN, when set,
// is sent as a bearer token to every registry looked up, but only over https
// or to a loopback host. A version the registry does not serve yet is
// looked up again after [language.InitialBackoff], doubling each time, until
// the timeout, counted from the start of the run, passes; it then fails with
// [language.CodeUnresolved]. Each request is stopped when the timeout
// passes, or after [language.MinDownload] when less is left, but never runs
// longer than the timeout.
//
// A registry that answers 401 or 403 fails at once with [language.CodeVerify],
// since waiting does not grant access. A version matches when the registry
// records no gitHead for it, as it does for a package not published from a
// repository, or records the release commit.
//
// A package distributed any other way than through a registry is left out: it
// is checked by the pipeline's tag-level checks. Every request stops when ctx
// is done.
func (Stages) Verify(ctx context.Context, req language.VerifyRequest) ([]language.Verified, error) {
	targets := slices.DeleteFunc(slices.Clone(req.Targets), func(t language.Target) bool {
		return cmp.Or(t.Distribution, config.Distributions[config.LanguageTypeScript].Default) != config.DistributionRegistry
	})
	if len(targets) == 0 {
		return nil, nil
	}
	d := req.Deps
	timeout := cmp.Or(req.Options.Timeout, language.DefaultTimeout)
	deadline := d.Now().Add(timeout)
	token := d.Getenv(tokenEnv)
	var out []language.Verified
	for _, t := range targets {
		registry, err := registryOf(t)
		if err != nil {
			return nil, err
		}
		got, err := resolve(ctx, d, registry, token, t, deadline, timeout)
		if err != nil {
			return nil, err
		}
		v := language.Verified{Tag: t.Tag, Registry: registry, GitHead: got.GitHead, Matches: true}
		if got.GitHead != "" && got.GitHead != t.Commit {
			v.Matches = false
			v.Problems = []string{fmt.Sprintf("%s %s: %s records gitHead %s, the release commit is %s",
				t.Name, t.Version, registry, got.GitHead, t.Commit)}
		}
		out = append(out, v)
	}
	return out, nil
}

// resolve looks t up on registry until the registry serves it or deadline
// passes. Each request runs until deadline, or for [language.MinDownload] when
// less is left, and for no longer than timeout.
func resolve(ctx context.Context, d language.VerifyDeps, registry, token string, t language.Target, deadline time.Time, timeout time.Duration) (metadata, error) {
	version := strings.TrimPrefix(t.Version, "v")
	endpoint := registry + "/" + strings.ReplaceAll(t.Name, "/", "%2f") + "/" + version
	withheld := token != "" && !tokenAllowed(registry)
	if withheld {
		token = ""
	}
	wait := language.InitialBackoff
	for {
		attempt, cancel := context.WithTimeout(ctx, min(max(deadline.Sub(d.Now()), language.MinDownload), timeout))
		got, err := lookupVersion(attempt, d.HTTP, endpoint, token, withheld, registry)
		cancel()
		if err == nil {
			return got, nil
		}
		if _, denied := err.(accessError); denied {
			return metadata{}, &output.Error{Code: language.CodeVerify, Message: fmt.Sprintf("%s@%s (%s): %v", t.Name, version, t.Tag, err)}
		}
		left := deadline.Sub(d.Now())
		if left <= 0 {
			return metadata{}, &output.Error{Code: language.CodeUnresolved, Message: fmt.Sprintf(
				"%s@%s (%s) was not on %s within %s: %v", t.Name, version, t.Tag, registry, timeout, err)}
		}
		d.Sleep(min(wait, left))
		wait *= 2
	}
}

// accessError is a registry refusing a request for want of credentials.
type accessError string

func (e accessError) Error() string { return string(e) }

// lookupVersion makes one request for url. An answer other than 200 is an
// error, an [accessError] for a 401 or 403.
func lookupVersion(ctx context.Context, c language.HTTPClient, endpoint, token string, withheld bool, registry string) (metadata, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return metadata{}, err
	}
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.Do(req)
	if err != nil {
		return metadata{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		switch {
		case withheld:
			return metadata{}, accessError(fmt.Sprintf("%s answered %s; %s is sent only over https", registry, resp.Status, tokenEnv))
		case token == "":
			return metadata{}, accessError(fmt.Sprintf("%s answered %s; set %s to read a private registry", registry, resp.Status, tokenEnv))
		}
		return metadata{}, accessError(fmt.Sprintf("%s answered %s to %s", registry, resp.Status, tokenEnv))
	default:
		return metadata{}, fmt.Errorf("%s answered %s", registry, resp.Status)
	}
	var got metadata
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxMetadata)).Decode(&got); err != nil {
		return metadata{}, fmt.Errorf("%s sent metadata that is not JSON: %w", registry, err)
	}
	return got, nil
}
