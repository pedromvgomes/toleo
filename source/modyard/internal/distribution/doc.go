// Package distribution holds the checks that keep the repository's distribution surface, the
// composite action action.yml and the reusable workflow .github/workflows/release.yml, consistent
// with the modyard binary: the release key the action trusts is the key the binary embeds, the
// action's steps are pinned and ordered so a release is verified before it runs, and the
// workflow's triggers, permissions and pins keep a release a matter of merging the release pull
// request.
package distribution
