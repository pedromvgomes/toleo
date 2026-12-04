package modrewrite

import (
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/language/gomod"
)

func init() { language.RegisterLoader(gomod.Loader{}) }
