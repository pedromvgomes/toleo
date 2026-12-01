// Command modyard is the shell around internal/app: it builds the App from the
// running binary's build information and exits with its exit code.
package main

import (
	"os"

	"github.com/vipengele/modyard/source/internal/app"
)

// exit ends the process with a code. A test replaces it to run main in-process.
var exit = os.Exit

func main() {
	exit(app.New(app.Production()).Execute())
}
