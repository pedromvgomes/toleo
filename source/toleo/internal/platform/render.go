package platform

import (
	"strconv"
	"strings"

	"github.com/pedromvgomes/toleo/internal/pipeline"
)

// ManagedMarker is the text every managed file carries in its first line, saying that toleo owns it.
const ManagedMarker = "Managed by toleo"

// ScaffoldContract is the version of the contract between the managed files and the scaffolds
// they call: the inputs the scaffolds receive and what they must do with them. The build and ship
// scaffolds conclude `success` for every module the plan lists, those with nothing to do
// included: the stage after them runs only on its predecessor's success, so a scaffold that skips
// stops the module's release as a failure would. A scaffold names the version it was written for
// with [ContractLine].
const ScaffoldContract = 3

// MinScaffoldContract is the oldest contract the managed files still call a scaffold by: a
// scaffold naming any version from it to [ScaffoldContract] is current.
const MinScaffoldContract = 2

const contractKey = "toleo-scaffold-contract"

// ContractLine is the comment line a scaffold carries to name the contract it follows.
func ContractLine() string {
	return "# " + contractKey + ": " + strconv.Itoa(ScaffoldContract)
}

// ReadContract returns the contract version the scaffold content names, and false when it names
// none or a value that is not a number.
func ReadContract(content []byte) (int, bool) {
	prefix := "# " + contractKey + ":"
	for _, line := range strings.Split(string(content), "\n") {
		rest, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), prefix)
		if !ok {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(rest))
		return n, err == nil
	}
	return 0, false
}

// Mode is who owns a rendered file's content once it exists.
type Mode string

const (
	// ModeManaged is a file toleo owns: any difference from the rendering is drift, and sync
	// rewrites it.
	ModeManaged Mode = "managed"
	// ModeScaffold is a file toleo creates once and the repository owns from then on. toleo
	// never compares, rewrites or deletes it.
	ModeScaffold Mode = "scaffold"
)

// File is one rendered file.
type File struct {
	// Path is relative to the repository root and slash-separated.
	Path string
	// Mode is who owns the file's content.
	Mode Mode
	// Content is the rendered bytes. For a scaffold it is the stub written when the file does
	// not exist.
	Content []byte
}

// RenderInput is what a rendering needs besides the model.
type RenderInput struct {
	// SigningKey is the minisign public key release archives are verified against, as its
	// base64 key line.
	SigningKey string
	// Repository is the repository the pipeline belongs to, as owner/name.
	Repository string
}

// Renderer renders the pipeline of a model into the files of one CI platform. The files are the
// same for the same model and input, sorted by path.
type Renderer interface {
	Render(model pipeline.Model, in RenderInput) ([]File, error)
}
