package workspace

import (
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/language/generic"
	gomodloader "github.com/pedromvgomes/toleo/internal/language/gomod"
)

func init() { language.RegisterLoader(gomodloader.Loader{}); language.RegisterLoader(generic.Loader{}) }
