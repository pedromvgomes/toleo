package statuscmd

import (
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/language/generic"
	"github.com/pedromvgomes/toleo/internal/language/gomod"
)

func init() { language.RegisterLoader(gomod.Loader{}); language.RegisterLoader(generic.Loader{}) }
