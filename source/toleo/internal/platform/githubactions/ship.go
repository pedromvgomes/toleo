package githubactions

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/pedromvgomes/toleo/internal/platform"
)

// CodeShipContract is the error code, and the check id, of a release refused because the ship
// workflow does not handle channels: a pre-release, or a stable version of an older line.
const CodeShipContract = "ship-contract"

// channelContract is the scaffold contract a ship workflow names to say it handles the channel
// and latest of a release. It stays put when [platform.ScaffoldContract] rises.
const channelContract = 3

// ShipRefusal returns why the releases, each a module directory and a version that is not the
// newest stable one of its module (a pre-release, or a stable version of an older line), are
// refused given the ship workflow in fsys, and "" when they are not. A workflow naming no
// contract, or one below 3, does not handle channels. A repository without the file does not use
// the generated pipeline, so nothing is refused. The file is not read when there are no releases.
func ShipRefusal(fsys fs.FS, releases []string) (string, error) {
	if len(releases) == 0 {
		return "", nil
	}
	content, err := fs.ReadFile(fsys, ShipPath)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read %s: %w", ShipPath, err)
	}
	if n, _ := platform.ReadContract(content); n >= channelContract {
		return "", nil
	}
	return fmt.Sprintf("release %s is a pre-release or a stable version of an older line, which needs "+
		"a ship workflow that handles channels: make %s handle them, then set its contract line to `# toleo-scaffold-contract: %d` (see docs/ci.md)",
		strings.Join(releases, ", "), ShipPath, channelContract), nil
}
