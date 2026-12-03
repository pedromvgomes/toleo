package planfile

// Pending returns the releases of f whose tag does not exist in tags, in the
// order f lists them. A release's tag is its module's tag prefix followed by
// its version; prefix maps a release's Path to that prefix, which is empty for
// a module tagged with bare versions and ends in a slash otherwise. The plan
// file does not store the prefix, so the caller resolves it from the config.
// The result is nil when nothing is pending.
func Pending(f File, tags []string, prefix func(path string) string) []Release {
	existing := make(map[string]struct{}, len(tags))
	for _, t := range tags {
		existing[t] = struct{}{}
	}
	var pending []Release
	for _, r := range f.Releases {
		if _, ok := existing[prefix(r.Path)+r.Version]; !ok {
			pending = append(pending, r)
		}
	}
	return pending
}
