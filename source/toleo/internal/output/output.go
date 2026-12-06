// Package output prints a command's result either for a person or as the JSON
// envelope a script reads. The envelope carries the schema version and the
// command name beside the payload, and a failed command prints the same
// envelope with an error object in place of the data.
package output

import (
	"encoding/json"
	"errors"
	"io"
)

// SchemaVersion is the version of the JSON interface. Each command's data is
// part of that interface. Adding a field does not change it; removing or
// renaming a field of the envelope or of any command's data, or changing its
// type or meaning, does.
const SchemaVersion = 10

// CodeInternal is the code of an error that is not an [Error].
const CodeInternal = "internal"

// Envelope is the JSON document a successful command prints.
type Envelope struct {
	Schema  int    `json:"schema"`
	Command string `json:"command"`
	Data    any    `json:"data"`
}

// ErrorEnvelope is the JSON document a failed command prints.
type ErrorEnvelope struct {
	Schema  int       `json:"schema"`
	Command string    `json:"command"`
	Error   ErrorBody `json:"error"`
}

// ErrorBody is the error object of an [ErrorEnvelope]. Code is stable and meant
// for a script to branch on; Message is for a person to read.
type ErrorBody struct {
	Message string `json:"message"`
	Code    string `json:"code"`
}

// Error is an error with a stable code. In JSON mode the code reaches the
// error envelope unchanged.
type Error struct {
	Code    string
	Message string
}

// Error returns the message.
func (e *Error) Error() string { return e.Message }

// Printer writes a command's output in the mode its --json flag selects.
type Printer struct {
	json bool
	w    io.Writer
}

// NewPrinter returns a Printer that writes JSON envelopes to w when json is
// true and human output otherwise.
func NewPrinter(json bool, w io.Writer) *Printer {
	return &Printer{json: json, w: w}
}

// JSON reports whether the printer writes JSON envelopes.
func (p *Printer) JSON() bool { return p.json }

// Print writes data in an envelope in JSON mode. In human mode it calls human
// with the writer and prints nothing itself.
func (p *Printer) Print(command string, data any, human func(io.Writer) error) error {
	if !p.json {
		return human(p.w)
	}
	return p.write(Envelope{Schema: SchemaVersion, Command: command, Data: data})
}

// PrintError writes the error envelope for err in JSON mode and returns err,
// or the failure to write the envelope, so the caller still exits non-zero. An
// [Error] keeps its code and any other error gets [CodeInternal]. In human mode
// it writes nothing and returns err for the framework to print.
func (p *Printer) PrintError(command string, err error) error {
	if !p.json {
		return err
	}
	body := ErrorBody{Message: err.Error(), Code: CodeInternal}
	var coded *Error
	if errors.As(err, &coded) {
		body.Code = coded.Code
	}
	if werr := p.write(ErrorEnvelope{Schema: SchemaVersion, Command: command, Error: body}); werr != nil {
		return errors.Join(err, werr)
	}
	return err
}

// write marshals v indented and writes it with a trailing newline.
func (p *Printer) write(v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = p.w.Write(append(b, '\n'))
	return err
}
