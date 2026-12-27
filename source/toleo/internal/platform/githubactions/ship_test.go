package githubactions

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
)

type deniedFS struct{}

func (deniedFS) Open(string) (fs.File, error) { return nil, fs.ErrPermission }

func TestShipRefusal(t *testing.T) {
	ship := func(content string) fs.FS {
		return fstest.MapFS{ShipPath: &fstest.MapFile{Data: []byte(content)}}
	}
	betas := []string{"libs/a v1.0.0-beta.1", "libs/b v2.0.0-beta.2"}
	for name, c := range map[string]struct {
		fsys    fs.FS
		refused bool
	}{
		"contract 2":   {ship("# toleo-scaffold-contract: 2\n"), true},
		"no line":      {ship("name: mine\n"), true},
		"contract 3":   {ship("# toleo-scaffold-contract: 3\n"), false},
		"contract 4":   {ship("# toleo-scaffold-contract: 4\n"), false},
		"missing file": {fstest.MapFS{}, false},
	} {
		msg, err := ShipRefusal(c.fsys, betas)
		if err != nil || (msg != "") != c.refused {
			t.Errorf("%s: message %q, error %v", name, msg, err)
		}
		if !c.refused {
			continue
		}
		for _, want := range []string{betas[0], betas[1], ShipPath, "`# toleo-scaffold-contract: 3`", "docs/ci.md"} {
			if !strings.Contains(msg, want) {
				t.Errorf("%s: message %q lacks %q", name, msg, want)
			}
		}
	}
	if _, err := ShipRefusal(deniedFS{}, betas); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("unreadable file: error %v", err)
	}
	if msg, err := ShipRefusal(deniedFS{}, nil); msg != "" || err != nil {
		t.Errorf("nothing to refuse: message %q, error %v", msg, err)
	}
}
