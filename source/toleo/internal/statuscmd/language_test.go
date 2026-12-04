package statuscmd

import (
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/language/generic"
	"github.com/pedromvgomes/toleo/internal/language/gomod"
	"github.com/pedromvgomes/toleo/internal/language/typescript"
)

func init() {
	language.RegisterLoader(gomod.Loader{})
	language.RegisterLoader(generic.Loader{})
	language.RegisterLoader(typescript.Loader{})
}
