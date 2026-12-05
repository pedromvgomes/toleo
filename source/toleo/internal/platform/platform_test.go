package platform_test

import (
	"testing"

	"github.com/pedromvgomes/toleo/internal/platform"
	"github.com/pedromvgomes/toleo/internal/platform/githubactions"
	"github.com/pedromvgomes/toleo/internal/platform/platformtest"
)

func TestImplementationsSatisfyThePlatform(t *testing.T) {
	var _ platform.Platform = githubactions.Platform{}
	var _ platform.Platform = (*platformtest.Fake)(nil)
}
