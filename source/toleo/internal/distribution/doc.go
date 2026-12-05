// Package distribution holds the checks of the pipeline this repository releases itself with:
// the managed workflow toleo.yml and the install action .github/actions/toleo that `toleo repo
// sync` renders, equal to what the renderer produces for this repository; the build and ship stages
// toleo.yml calls, which are this repository's own; and the agentic stack it publishes. The key
// the install action trusts is the key the binary embeds, its steps are pinned and ordered so a
// release is verified before it runs, and the workflows' triggers, permissions and pins keep a
// release a matter of merging the release pull request.
package distribution
