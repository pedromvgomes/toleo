package output

import "testing"

func TestRedactURLsLeavesNoCredentialOfAURL(t *testing.T) {
	for name, tt := range map[string]struct{ in, want string }{
		"npm resolved":     {`"resolved": "https://user:s3cret@r.example/x/-/x-1.5.0.tgz",`, `"resolved": "https://r.example/[redacted]",`},
		"git over https":   {`"x": "git+https://s3cret@example.com/a.git#v1"`, `"x": "git+https://example.com/[redacted]"`},
		"git over ssh":     {`"x": "git+ssh://git:s3cret@example.com/a.git"`, `"x": "git+ssh://example.com/[redacted]"`},
		"yarn v1":          {`  resolved "https://user:s3cret@r.example/x.tgz#abc"`, `  resolved "https://r.example/[redacted]"`},
		"berry resolution": {`  resolution: "x@https://user:s3cret@example.com/a.git#commit=abc"`, `  resolution: "x@https://example.com/[redacted]"`},
		"pnpm tarball":     {`  resolution: {tarball: https://user:s3cret@r.example/x.tgz}`, `  resolution: {tarball: https://r.example/[redacted]`},
		"berry archive URL": {`  resolution: "x@npm:1.0.0::__archiveUrl=https%3A%2F%2Fuser%3As3cret%40r.example%2Fx.tgz"`,
			`  resolution: "x@npm:1.0.0::__archiveUrl=https%3A%2F%2F[redacted]"`},
		"berry patch of an archive URL": {`"x@patch:x@npm%3A1.0.0%3A%3A__archiveUrl=https%253a%252f%252fuser%253As3cret%2540r.example#./p"`,
			`"x@patch:x@npm%3A1.0.0%3A%3A__archiveUrl=https%253a%252f%252f[redacted]"`},
		"encoded URL in a password": {`https://user:s3cret%3A%2F%2Ftail@r.example/x.tgz`, `https://r.example/[redacted]`},
		"encoded URL after a path": {`"x@https://user:s3cret@r.example/x.tgz::__archiveUrl=https%3A%2F%2Fuser%3As3cret%40q.example%2Fx.tgz"`,
			`"x@https://r.example/[redacted]"`},
		"encoded URL after a host": {`"x@https://user:s3cret@r.example::__archiveUrl=https%3A%2F%2Fuser%3As3cret%40q.example%2Fx.tgz"`,
			`"x@https://r.example::__archiveUrl=https%3A%2F%2F[redacted]"`},
		"encoded URL before a plain one": {`"x@npm:1.0.0::__archiveUrl=https%3A%2F%2Fuser%3As3cret%40q.example%2Fx.tgz::from=https://user:s3cret@r.example/x.tgz"`,
			`"x@npm:1.0.0::__archiveUrl=https%3A%2F%2F[redacted]"`},
		"no URL": {`"x": "^1.0.0", "y": "file:../y", "z": "npm%3A1.0.0"`, `"x": "^1.0.0", "y": "file:../y", "z": "npm%3A1.0.0"`},
	} {
		if got := RedactURLs(tt.in); got != tt.want {
			t.Errorf("%s: RedactURLs(%q) = %q, want %q", name, tt.in, got, tt.want)
		}
	}
}
