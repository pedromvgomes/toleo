package output

import (
	"io"

	"go.vipengele.org/cli/spec"
)

// JSONFlag is the --json flag of a command that prints an envelope. It is
// listed in the command's Flags.
var JSONFlag = spec.BoolFlag("json", "print the result as a JSON document")

// DryRunFlag is the --dry-run flag of a command that changes state. It is
// listed in the command's Flags.
var DryRunFlag = spec.BoolFlag("dry-run", "report what would change without changing it")

// PrinterFor returns the Printer for a run of a command that lists [JSONFlag],
// writing to the invocation's standard output.
func PrinterFor(inv *spec.Invocation) *Printer {
	return NewPrinter(JSONFlag.Get(inv), inv.Env.Stdout)
}

// EffectsFor returns the [Effects] for a run of a command that lists
// [DryRunFlag]: [Real] without the flag and a [DryRun] with it. The DryRun
// prints to standard output, or to standard error when the command also lists
// [JSONFlag] and it is set, so the envelope stays the only thing on standard
// output.
func EffectsFor(inv *spec.Invocation) Effects {
	if !DryRunFlag.Get(inv) {
		return Real{}
	}
	var w io.Writer = inv.Env.Stdout
	if JSONFlag.Get(inv) {
		w = inv.Env.Stderr
	}
	return NewDryRun(w)
}
