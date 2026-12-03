package main

import (
	"os"
	"testing"
)

func TestMainExitsWithTheAppsExitCode(t *testing.T) {
	args, restore := os.Args, exit
	t.Cleanup(func() { os.Args, exit = args, restore })

	// "version" is exempt from the update check, so the run touches no network.
	os.Args = []string{"toleomoja", "version"}
	code := -1
	exit = func(c int) { code = c }

	main()
	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
}
