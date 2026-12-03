// Package distribution holds the checks that keep the repository's distribution surface, the
// composite action action.yml and the reusable workflows plan.yml, release-pr.yml, tag.yml and
// announce.yml of .github/workflows, consistent with the toleomoja binary: the release key the action
// trusts is the key the binary embeds, the action's steps are pinned and ordered so a release is
// verified before it runs, and the workflows' triggers, permissions and pins keep a release a
// matter of merging the release pull request. It also holds the checks of the pipeline this
// repository releases itself with, toleomoja.yml and the build and ship stages it calls.
package distribution
