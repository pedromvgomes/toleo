package verifycmd

import (
	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/language/golang"
	"github.com/pedromvgomes/toleo/internal/language/gomod"
)

func init() {
	language.RegisterLoader(gomod.Loader{})
	language.RegisterStages(config.LanguageGo, golang.Stages{})
}
