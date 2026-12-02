package initcmd

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"go.vipengele.org/cli/spec"

	"github.com/vipengele/modyard/internal/appsetup"
	"github.com/vipengele/modyard/internal/git"
	"github.com/vipengele/modyard/internal/github"
	"github.com/vipengele/modyard/internal/output"
)

// AppFlag is the --app flag: create the GitHub App modyard releases with, install it on
// the repository and store its credentials as repository secrets, instead of writing the
// workspace files.
var AppFlag = spec.BoolFlag("app",
	"create the GitHub App modyard releases with, install it on the repository and store its credentials as repository secrets")

// OrgFlag is the --org flag of --app: the organization that owns the App.
var OrgFlag = spec.StringFlag("org",
	"the organization that owns the App with --app; the repository owner when that is an organization, your account otherwise")

// TimeoutFlag is the --timeout flag of --app: how long to wait for the App's installation,
// as a Go duration.
var TimeoutFlag = spec.StringFlag("timeout",
	"how long --app waits for the App to be installed, as a duration such as 90s or 10m", spec.Default(DefaultTimeout))

// AppIDSecretFlag is the --app-id-secret flag of --app: the repository secret that holds
// the App's id.
var AppIDSecretFlag = spec.StringFlag("app-id-secret",
	"the repository secret --app stores the App id in", spec.Default(appsetup.DefaultAppIDSecret))

// PrivateKeySecretFlag is the --private-key-secret flag of --app: the repository secret
// that holds the App's private key.
var PrivateKeySecretFlag = spec.StringFlag("private-key-secret",
	"the repository secret --app stores the App private key in", spec.Default(appsetup.DefaultPrivateKeySecret))

// DefaultTimeout is how long --app waits for the installation unless --timeout says
// otherwise.
const DefaultTimeout = "10m"

// The modes of an --app run, as [AppResult.Mode] reports them. They differ from the modes
// of [Result] and [ReleaseResult], so a consumer of the JSON envelope tells the data
// shapes apart by the mode.
const (
	// ModeApp creates the App, installs it and stores the secrets.
	ModeApp = "app"
	// ModeAppDryRun starts nothing and reports the manifest and the steps of a run.
	ModeAppDryRun = "app-dry-run"
)

const (
	// dryRunRedirect is the manifest's redirect URL in [ModeAppDryRun]: a run picks a free
	// loopback port, so the real address is not known beforehand.
	dryRunRedirect = "http://127.0.0.1:{port}/callback"
	// httpTimeout bounds each request of an --app run.
	httpTimeout = 30 * time.Second
	// maxOwnerBytes bounds the owner lookup's response.
	maxOwnerBytes = 1 << 20
)

// AppResult is the data of "modyard init --app" in its JSON envelope. It never holds the
// App's private key.
type AppResult struct {
	// Mode is [ModeApp] or [ModeAppDryRun].
	Mode string `json:"mode"`
	// Repo is the repository, as owner/name.
	Repo string `json:"repo"`
	// Org is the organization that owns the App, absent when the signed-in user does. In
	// [ModeAppDryRun] without --org it is absent too: the owner is looked up on GitHub.
	Org string `json:"org,omitempty"`
	// AppID, AppSlug and InstallationID identify the App and its installation on the
	// repository. They are absent in [ModeAppDryRun].
	AppID          int64  `json:"app_id,omitempty"`
	AppSlug        string `json:"app_slug,omitempty"`
	InstallationID int64  `json:"installation_id,omitempty"`
	// Secrets are the repository secrets that hold the App id and the private key, in
	// that order.
	Secrets []string `json:"secrets"`
	// Manifest is the App manifest a run posts to GitHub, present in [ModeAppDryRun] only.
	Manifest *appsetup.Manifest `json:"manifest,omitempty"`
	// Steps are the steps a run takes, present in [ModeAppDryRun] only.
	Steps []string `json:"steps,omitempty"`
}

// appDeps are the process boundaries --app crosses.
type appDeps struct {
	// run runs git.
	run git.Runner
	// ghAuthToken returns the token of the gh CLI.
	ghAuthToken func() (string, error)
	// http calls GitHub. Nil selects a client with a 30 second timeout.
	http *http.Client
	// apiBase and webBase are the REST API root and the web host. Empty selects GitHub's.
	apiBase, webBase string
	// goos names the platform whose handler opens URLs, as runtime.GOOS does.
	goos string
	// start runs a program without waiting for it.
	start func(name string, args ...string) error
	// clock times the wait for the installation.
	clock appsetup.Clock
	// rand is the source of every random value.
	rand io.Reader
}

// osAppDeps are the process boundaries of the operating system.
func osAppDeps() appDeps {
	return appDeps{
		run:         git.RunGit,
		ghAuthToken: github.GhAuthToken,
		http:        &http.Client{Timeout: httpTimeout},
		goos:        runtime.GOOS,
		start:       startProcess,
		clock:       appsetup.RealClock(),
		rand:        rand.Reader,
	}
}

// command builds the process startProcess runs.
var command = exec.Command

// startProcess starts the program name with args, without a shell and without waiting for
// it to finish.
func startProcess(name string, args ...string) error {
	cmd := command(name, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// appFlagsSet reports whether the invocation sets a flag that only --app acts on.
func appFlagsSet(inv *spec.Invocation) bool {
	return OrgFlag.IsSet(inv) || TimeoutFlag.IsSet(inv) || AppIDSecretFlag.IsSet(inv) || PrivateKeySecretFlag.IsSet(inv)
}

// runApp creates the GitHub App, installs it on the repository of the invocation and
// stores its credentials, or reports what it would do under --dry-run, and prints the
// result. Progress and the URLs the user opens go to standard error, so standard output
// carries the result alone.
func runApp(ctx context.Context, inv *spec.Invocation, d appDeps) error {
	p := output.PrinterFor(inv)
	if !AppFlag.Get(inv) {
		return p.PrintError(Name, &output.Error{Code: CodeUsage, Message: "--" + OrgFlag.Name() + ", --" + TimeoutFlag.Name() +
			", --" + AppIDSecretFlag.Name() + " and --" + PrivateKeySecretFlag.Name() + " need --" + AppFlag.Name()})
	}
	timeout, err := time.ParseDuration(TimeoutFlag.Get(inv))
	if err != nil || timeout <= 0 {
		return p.PrintError(Name, &output.Error{Code: CodeUsage, Message: "--" + TimeoutFlag.Name() + " is not a positive duration"})
	}
	repo, err := github.ResolveRepo(
		func(key string) string { v, _ := inv.Env.LookupEnv(key); return v },
		func() (string, error) {
			out, err := d.run(inv.Env.WorkDir, "remote", "get-url", "origin")
			return string(out), err
		})
	if err != nil {
		return p.PrintError(Name, err)
	}
	secrets := []string{AppIDSecretFlag.Get(inv), PrivateKeySecretFlag.Get(inv)}
	res := AppResult{Mode: ModeApp, Repo: repo.String(), Org: OrgFlag.Get(inv), Secrets: secrets}
	flow := appsetup.Flow{Repo: repo, Org: res.Org, HTTP: d.http, APIBase: d.apiBase, WebBase: d.webBase, Rand: d.rand}
	if output.DryRunFlag.Get(inv) {
		res.Mode = ModeAppDryRun
		manifest := flow.Manifest(dryRunRedirect)
		res.Manifest = &manifest
		res.Steps = appSteps(repo, res.Org, secrets)
		return p.Print(Name, res, res.human)
	}
	if err := d.create(ctx, inv, repo, timeout, &res); err != nil {
		return p.PrintError(Name, err)
	}
	return p.Print(Name, res, res.human)
}

// create runs the flow: the user's token, the App's creation, its installation and the
// secrets, filling res as each step completes.
func (d appDeps) create(ctx context.Context, inv *spec.Invocation, repo github.Repo, timeout time.Duration, res *AppResult) error {
	token, err := github.ResolveToken(
		func(key string) string { v, _ := inv.Env.LookupEnv(key); return v },
		d.ghAuthToken)
	if err != nil {
		return err
	}
	if res.Org == "" {
		isOrg, err := d.ownerIsOrg(ctx, token, repo.Owner)
		if err != nil {
			return err
		}
		if isOrg {
			res.Org = repo.Owner
		}
	}
	open := appsetup.NewOpener(d.goos, d.start)
	flow := appsetup.Flow{Repo: repo, Org: res.Org, Open: open, Out: inv.Env.Stderr, HTTP: d.http, APIBase: d.apiBase, WebBase: d.webBase, Rand: d.rand}
	app, err := flow.CreateApp(ctx)
	if err != nil {
		return err
	}
	res.AppID, res.AppSlug = app.ID, app.Slug
	installer := appsetup.Installer{
		App: app, Repo: repo, HTTP: d.http, APIBase: d.apiBase, WebBase: d.webBase,
		Clock: d.clock, Out: inv.Env.Stderr, Open: open,
	}
	inst, err := installer.WaitForInstallation(ctx, timeout)
	if err != nil {
		return fmt.Errorf("the GitHub App %s is created: %w", app.Slug, err)
	}
	res.InstallationID = inst.ID
	client := github.NewREST(repo, token, d.http, d.apiBase)
	if err := appsetup.StoreApp(client, app, res.Secrets[0], res.Secrets[1], d.rand); err != nil {
		return fmt.Errorf("the GitHub App %s is created and installed, but its credentials are not stored: %w", app.Slug, err)
	}
	return nil
}

// ownerIsOrg reports whether the GitHub account owner is an organization.
func (d appDeps) ownerIsOrg(ctx context.Context, token, owner string) (bool, error) {
	client := d.http
	if client == nil {
		client = &http.Client{Timeout: httpTimeout}
	}
	base := strings.TrimRight(d.apiBase, "/")
	if base == "" {
		base = "https://api.github.com"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/users/"+url.PathEscape(owner), nil)
	if err != nil {
		return false, fmt.Errorf("look up %s: %w", owner, err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", "modyard")
	resp, err := client.Do(req)
	if err != nil {
		return false, fmt.Errorf("look up %s: %w", owner, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return false, errors.New("look up " + owner + ": GitHub returned status " + strconv.Itoa(resp.StatusCode))
	}
	var account struct {
		Type string `json:"type"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxOwnerBytes)).Decode(&account); err != nil {
		return false, errors.New("look up " + owner + ": response is not valid JSON")
	}
	return account.Type == "Organization", nil
}

// appSteps lists the steps of an --app run, for a dry run to report.
func appSteps(repo github.Repo, org string, secrets []string) []string {
	owner := "the repository owner when that is an organization, your GitHub account otherwise"
	if org != "" {
		owner = "the organization " + org
	}
	return []string{
		"start a loopback server and open its page in the browser, which posts the manifest to GitHub",
		"confirm the App's creation on GitHub; its owner is " + owner,
		"exchange the code GitHub redirects back with for the App's id and private key",
		"open the App's installation page and wait for you to install it on " + repo.String(),
		"store the App id as the secret " + secrets[0] + " and the private key as the secret " + secrets[1] + " of " + repo.String(),
	}
}

// human prints the steps and the manifest of a dry run, and otherwise what a run did.
func (r AppResult) human(w io.Writer) error {
	var b strings.Builder
	if r.Mode == ModeAppDryRun {
		fmt.Fprintf(&b, "would create a GitHub App for %s:\n", r.Repo)
		for i, s := range r.Steps {
			fmt.Fprintf(&b, "  %d. %s\n", i+1, s)
		}
		fmt.Fprintf(&b, "manifest:\n%s\n", r.Manifest.JSON())
	} else {
		fmt.Fprintf(&b, "created the GitHub App %s (ID %d) and installed it on %s\n", r.AppSlug, r.AppID, r.Repo)
		fmt.Fprintf(&b, "stored the secrets %s and %s\n", r.Secrets[0], r.Secrets[1])
	}
	_, err := io.WriteString(w, b.String())
	return err
}
