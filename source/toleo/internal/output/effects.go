package output

import (
	"fmt"
	"io"
)

// Effects performs a command's state-changing steps. Each step is described by
// the phrase that completes "would ", such as "tag libs/a/v0.2.0", and carries
// the function that does it.
type Effects interface {
	// Do performs the step, or in a dry run only reports it, and returns the
	// step's error.
	Do(desc string, fn func() error) error
}

// Real is the [Effects] that runs every step.
type Real struct{}

// Do runs fn and returns its error.
func (Real) Do(_ string, fn func() error) error { return fn() }

// DryRun is the [Effects] that runs no step. It prints "would <desc>" for each
// step, in call order, and records the descriptions.
type DryRun struct {
	w       io.Writer
	planned []string
}

// NewDryRun returns a DryRun that prints to w.
func NewDryRun(w io.Writer) *DryRun { return &DryRun{w: w} }

// Do records desc, prints it and never calls fn. A failure to print is
// returned.
func (d *DryRun) Do(desc string, _ func() error) error {
	d.planned = append(d.planned, desc)
	_, err := fmt.Fprintf(d.w, "would %s\n", desc)
	return err
}

// Descriptions returns the descriptions of the steps seen so far, in call order.
func (d *DryRun) Descriptions() []string {
	return append([]string(nil), d.planned...)
}

// Planned returns the descriptions e recorded when it is a [DryRun], so a
// command can put them in its JSON data, and nil for any other [Effects].
func Planned(e Effects) []string {
	if d, ok := e.(*DryRun); ok {
		return d.Descriptions()
	}
	return nil
}
