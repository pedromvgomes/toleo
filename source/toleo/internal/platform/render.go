package platform

import "github.com/pedromvgomes/toleo/internal/pipeline"

// ManagedMarker is the text every managed file carries in its first line, saying that toleo owns it.
const ManagedMarker = "Managed by toleo"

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
