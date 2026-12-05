// Package repocmd implements "toleo repo sync" and "toleo repo check", which keep the files of a
// repository's release pipeline in line with its .toleo.yaml and the dependencies between its
// modules.
//
// The files are rendered by a [platform.Renderer] from the [pipeline.Model] of the workspace. A
// managed file is one toleo owns: any difference on disk is drift, and sync rewrites it. A
// scaffold is the repository's own stage: toleo creates it once and never compares, rewrites or
// deletes it. A scaffold names the version of the contract it follows in one comment line, and
// one that exists but names another version is outdated: its owner brings it up to date by hand.
//
// A rendering depends on .toleo.yaml, the requirements between the modules, the signing key and
// the repository, and on nothing else, so the same inputs render the same bytes.
package repocmd
