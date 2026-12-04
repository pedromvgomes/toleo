package workspace

import (
	"github.com/pedromvgomes/toleo/internal/language"
	gomodloader "github.com/pedromvgomes/toleo/internal/language/gomod"
)

func init() { language.RegisterLoader(gomodloader.Loader{}) }
