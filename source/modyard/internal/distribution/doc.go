// Package distribution holds the checks that keep the repository's distribution surface, the
// composite action action.yml at the repository root, consistent with the modyard binary: the
// release key the action trusts is the key the binary embeds, and the action's steps are pinned
// and ordered so a release is verified before it runs.
package distribution
