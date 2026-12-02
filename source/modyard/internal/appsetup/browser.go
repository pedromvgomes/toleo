package appsetup

import (
	"errors"
	"strings"
)

// Opener shows url to the user, normally by opening it in a browser.
type Opener func(url string) error

// NewOpener returns an Opener that opens a URL with the platform's handler for goos:
// open on darwin, rundll32's url.dll FileProtocolHandler on windows, and xdg-open
// everywhere else. start runs a program with arguments; the URL is passed as one argument
// and never through a shell, so its characters cannot be read as shell syntax. Only
// http and https URLs are opened, so a URL can never be read as an option of the handler.
func NewOpener(goos string, start func(name string, args ...string) error) Opener {
	return func(url string) error {
		if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
			return errors.New("refusing to open a URL that is not http or https")
		}
		switch goos {
		case "darwin":
			return start("open", url)
		case "windows":
			return start("rundll32", "url.dll,FileProtocolHandler", url)
		default:
			return start("xdg-open", url)
		}
	}
}
