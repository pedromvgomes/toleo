package config

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
	"golang.org/x/mod/semver"
)

var (
	// yamlSyntax splits the message of a YAML syntax error into its optional
	// line number and its text.
	yamlSyntax = regexp.MustCompile(`(?s)^yaml: (?:line (\d+): )?(.*)$`)
	hexString  = regexp.MustCompile(`^[0-9a-fA-F]+$`)
)

// Load reads and parses [FileName] at the root of fsys. A missing file yields
// a [*NotFoundError].
func Load(fsys fs.FS) (Config, error) {
	data, err := fs.ReadFile(fsys, FileName)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, &NotFoundError{Path: FileName}
	}
	if err != nil {
		return Config{}, fmt.Errorf("read %s: %w", FileName, err)
	}
	return Parse(data)
}

// Parse validates the contents of a configuration file and returns the
// [Config] with defaults applied. Every problem is collected: a file with
// problems yields [Errors], listing all of them in line order.
func Parse(data []byte) (Config, error) {
	p := &parser{}
	cfg := p.document(data)
	if len(p.errs) == 0 {
		return cfg, nil
	}
	slices.SortStableFunc(p.errs, func(a, b *Error) int { return a.Line - b.Line })
	return Config{}, p.errs
}

// moduleRef is a module path named by a bump_on list, checked against the
// listed modules once all of them are known.
type moduleRef struct {
	node *yaml.Node
	key  string
	path string
}

// excludeRef is an exclude entry, checked against the listed modules.
type excludeRef struct {
	node *yaml.Node
	key  string
	path string
}

type parser struct {
	errs     Errors
	listed   []string
	refs     []moduleRef
	excludes []excludeRef
}

func (p *parser) fail(n *yaml.Node, key, format string, args ...any) {
	p.errs = append(p.errs, &Error{
		File:    FileName,
		Line:    n.Line,
		Key:     key,
		Message: fmt.Sprintf(format, args...),
	})
}

func (p *parser) document(data []byte) Config {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		p.syntax(err)
		return Config{}
	}
	if doc.Kind == 0 {
		p.fail(&yaml.Node{Line: 1}, "version", "is required")
		return Config{}
	}
	root := doc.Content[0]
	top, ok := p.mapping(root, "", "version", "defaults", "release", "pipeline", "exclude", "modules")
	if !ok {
		return Config{}
	}

	cfg := Config{
		Version:  SchemaVersion,
		Defaults: Defaults{InitialVersion: DefaultInitialVersion},
		Release:  Release{Branch: DefaultReleaseBranch},
		Pipeline: Pipeline{
			DefaultBranch: DefaultPipelineBranch,
		},
	}
	p.version(root, top["version"])
	if n, ok := top["defaults"]; ok {
		p.defaults(n, &cfg)
	}
	if n, ok := top["release"]; ok {
		p.release(n, &cfg)
	}
	if n, ok := top["pipeline"]; ok {
		p.pipeline(n, &cfg)
	}
	if n, ok := top["exclude"]; ok {
		p.exclude(n, &cfg)
	}
	if n, ok := top["modules"]; ok {
		p.modules(n, &cfg)
	}
	p.crossChecks()
	return cfg
}

// syntax records a YAML syntax error. The decoder prefixes its message with
// "yaml: " and, when it knows where, "line N: ".
func (p *parser) syntax(err error) {
	m := yamlSyntax.FindStringSubmatch(err.Error())
	line, convErr := strconv.Atoi(m[1])
	if convErr != nil {
		line = 1
	}
	p.fail(&yaml.Node{Line: line}, "", "invalid YAML: %s", m[2])
}

// mapping returns the values of a mapping node by key. A key outside allowed,
// or one repeated, is recorded as a problem and left out.
func (p *parser) mapping(n *yaml.Node, key string, allowed ...string) (map[string]*yaml.Node, bool) {
	if n.Kind != yaml.MappingNode {
		p.fail(n, key, "must be a mapping")
		return nil, false
	}
	out := make(map[string]*yaml.Node)
	for i := 0; i < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		full := join(key, k.Value)
		switch {
		case !slices.Contains(allowed, k.Value):
			p.fail(k, full, "unknown key")
		case out[k.Value] != nil:
			p.fail(k, full, "duplicate key")
		default:
			out[k.Value] = v
		}
	}
	return out, true
}

func join(parent, key string) string {
	if parent == "" {
		return key
	}
	return parent + "." + key
}

// text returns the value of a scalar node. Null is not text: an empty value
// must be written as "". The failure paths return the zero results by bare
// return: a caller reads the value only when ok.
func (p *parser) text(n *yaml.Node, key string) (s string, ok bool) {
	if n.Kind != yaml.ScalarNode || n.Tag == "!!null" {
		p.fail(n, key, "must be a string")
		return
	}
	return n.Value, true
}

func (p *parser) sequence(n *yaml.Node, key string) (items []*yaml.Node, ok bool) {
	if n.Kind != yaml.SequenceNode {
		p.fail(n, key, "must be a list")
		return
	}
	return n.Content, true
}

// path validates a slash-separated path relative to the repository root. "."
// is the root itself.
func (p *parser) path(n *yaml.Node, key string) (s string, ok bool) {
	if s, ok = p.text(n, key); !ok {
		return
	}
	if ok = fs.ValidPath(s) && !strings.Contains(s, `\`); !ok {
		p.fail(n, key, `invalid path %q: must be relative and slash-separated, with no "..", empty or trailing-slash elements`, s)
	}
	return s, ok
}

func (p *parser) semver(n *yaml.Node, key string) (s string, ok bool) {
	if s, ok = p.text(n, key); !ok {
		return
	}
	if ok = semver.IsValid(s); !ok {
		p.fail(n, key, "invalid semver %q", s)
	}
	return s, ok
}

func (p *parser) boolean(n *yaml.Node, key string) (b bool) {
	if n.Kind != yaml.ScalarNode || n.Tag != "!!bool" {
		p.fail(n, key, "must be true or false")
		return
	}
	return strings.EqualFold(n.Value, "true")
}

// bumpOn reads the string "all" or a list of module paths. The listed paths
// are checked against the modules later.
func (p *parser) bumpOn(n *yaml.Node, key string) BumpOn {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!str" && n.Value == "all" {
		return BumpOn{All: true}
	}
	if n.Kind != yaml.SequenceNode {
		p.fail(n, key, `must be a list of module paths or "all"`)
		return BumpOn{}
	}
	var b BumpOn
	for i, e := range n.Content {
		ekey := fmt.Sprintf("%s[%d]", key, i)
		if s, ok := p.text(e, ekey); ok {
			b.Modules = append(b.Modules, s)
			p.refs = append(p.refs, moduleRef{node: e, key: ekey, path: s})
		}
	}
	return b
}

func (p *parser) version(root, n *yaml.Node) {
	switch {
	case n == nil:
		p.fail(root, "version", "is required")
	case n.Kind != yaml.ScalarNode || n.Tag != "!!int" || n.Value != strconv.Itoa(SchemaVersion):
		p.fail(n, "version", "must be %d", SchemaVersion)
	}
}

func (p *parser) defaults(n *yaml.Node, cfg *Config) {
	m, ok := p.mapping(n, "defaults", "bump_on", "initial_version")
	if !ok {
		return
	}
	if v, ok := m["bump_on"]; ok {
		cfg.Defaults.BumpOn = p.bumpOn(v, "defaults.bump_on")
	}
	if v, ok := m["initial_version"]; ok {
		if s, ok := p.semver(v, "defaults.initial_version"); ok {
			cfg.Defaults.InitialVersion = s
		}
	}
}

func (p *parser) release(n *yaml.Node, cfg *Config) {
	m, ok := p.mapping(n, "release", "branch")
	if !ok {
		return
	}
	if v, ok := m["branch"]; ok {
		if s, ok := p.text(v, "release.branch"); ok {
			cfg.Release.Branch = s
		}
	}
}

// permissionNames are the keys of a GitHub Actions permissions block.
var permissionNames = []string{
	"actions", "attestations", "checks", "contents", "deployments", "discussions",
	"id-token", "issues", "models", "packages", "pages", "pull-requests",
	"repository-projects", "security-events", "statuses",
}

func (p *parser) pipeline(n *yaml.Node, cfg *Config) {
	m, ok := p.mapping(n, "pipeline", "default_branch", "stages", "bot")
	if !ok {
		return
	}
	pl := &cfg.Pipeline
	if v, ok := m["default_branch"]; ok {
		if s, ok := p.text(v, "pipeline.default_branch"); ok {
			if strings.TrimSpace(s) == "" {
				p.fail(v, "pipeline.default_branch", "must not be empty")
			} else {
				pl.DefaultBranch = s
			}
		}
	}
	if v, ok := m["stages"]; ok {
		p.stages(v, pl)
	}
	if v, ok := m["bot"]; ok {
		pl.Bot = p.bot(v)
	}
}

// bot reads the cleanup app. It returns nil unless all three keys are present
// and non-empty.
func (p *parser) bot(n *yaml.Node) *Bot {
	m, ok := p.mapping(n, "pipeline.bot", "environment", "id_variable", "key_secret")
	if !ok {
		return nil
	}
	b := &Bot{}
	bad := false
	field := func(name string, dst *string) {
		key := "pipeline.bot." + name
		v, ok := m[name]
		if !ok {
			p.fail(n, key, "is required")
			bad = true
			return
		}
		s, ok := p.text(v, key)
		if ok && strings.TrimSpace(s) == "" {
			p.fail(v, key, "must not be empty")
			ok = false
		}
		bad = bad || !ok
		if ok {
			*dst = s
		}
	}
	field("environment", &b.Environment)
	field("id_variable", &b.IDVariable)
	field("key_secret", &b.KeySecret)
	if bad {
		return nil
	}
	return b
}

func (p *parser) stages(n *yaml.Node, pl *Pipeline) {
	m, ok := p.mapping(n, "pipeline.stages", "build", "ship")
	if !ok {
		return
	}
	if v, ok := m["build"]; ok {
		pl.Build = p.stage(v, "pipeline.stages.build", false)
	}
	if v, ok := m["ship"]; ok {
		pl.Ship = p.stage(v, "pipeline.stages.ship", true)
	}
}

// stage reads one stage. A stage that may not write holds no credential, so
// any write permission is a problem.
func (p *parser) stage(n *yaml.Node, key string, mayWrite bool) Stage {
	var s Stage
	m, ok := p.mapping(n, key, "permissions")
	if !ok {
		return s
	}
	v, ok := m["permissions"]
	if !ok {
		return s
	}
	pkey := key + ".permissions"
	perms, ok := p.mapping(v, pkey, permissionNames...)
	if !ok {
		return s
	}
	for name, pv := range perms {
		nkey := pkey + "." + name
		level, ok := p.text(pv, nkey)
		switch {
		case !ok:
		case level == PermissionWrite && !mayWrite:
			p.fail(pv, nkey, "the stage is credential-free and may not write")
		case level != PermissionRead && level != PermissionWrite:
			p.fail(pv, nkey, "must be %q or %q, not %q: permissions only add to the baseline", PermissionRead, PermissionWrite, level)
		default:
			if s.Permissions == nil {
				s.Permissions = map[string]string{}
			}
			s.Permissions[name] = level
		}
	}
	return s
}

func (p *parser) exclude(n *yaml.Node, cfg *Config) {
	items, ok := p.sequence(n, "exclude")
	if !ok {
		return
	}
	for i, e := range items {
		key := fmt.Sprintf("exclude[%d]", i)
		if s, ok := p.path(e, key); ok {
			cfg.Exclude = append(cfg.Exclude, s)
			p.excludes = append(p.excludes, excludeRef{node: e, key: key, path: s})
		}
	}
}

func (p *parser) modules(n *yaml.Node, cfg *Config) {
	items, ok := p.sequence(n, "modules")
	if !ok {
		return
	}
	paths := map[string]int{}
	prefixes := map[string]int{}
	for i, item := range items {
		key := fmt.Sprintf("modules[%d]", i)
		m, ok := p.mapping(item, key, "path", "tag_prefix", "bump_on", "initial_version", "bootstrap_sha", "float_major", "latest", "language", "distribution")
		if !ok {
			continue
		}
		mod := Module{
			BumpOn:         cfg.Defaults.BumpOn,
			InitialVersion: cfg.Defaults.InitialVersion,
		}

		// The tag prefix defaults from the path, so a path that is missing,
		// invalid or repeated leaves the prefix unknown unless it is explicit.
		pathNode := item
		pathOK := false
		if v, ok := m["path"]; !ok {
			p.fail(item, key+".path", "is required")
		} else if s, ok := p.path(v, key+".path"); ok {
			pathNode = v
			if first, dup := paths[s]; dup {
				p.fail(v, key+".path", "duplicates modules[%d].path", first)
			} else {
				paths[s] = i
				mod.Path = s
				pathOK = true
				p.listed = append(p.listed, s)
			}
		}

		prefixNode, prefixKnown := pathNode, pathOK
		if pathOK {
			mod.TagPrefix = defaultTagPrefix(mod.Path)
		}
		if v, ok := m["tag_prefix"]; ok {
			if s, ok := p.text(v, key+".tag_prefix"); ok {
				prefixNode, prefixKnown = v, true
				mod.TagPrefix = withTrailingSlash(s)
			}
		}
		if prefixKnown {
			if first, dup := prefixes[mod.TagPrefix]; dup {
				p.fail(prefixNode, key+".tag_prefix", "duplicates modules[%d].tag_prefix %q", first, mod.TagPrefix)
			} else {
				prefixes[mod.TagPrefix] = i
			}
		}

		if v, ok := m["bump_on"]; ok {
			mod.BumpOn = p.bumpOn(v, key+".bump_on")
		}
		if v, ok := m["initial_version"]; ok {
			if s, ok := p.semver(v, key+".initial_version"); ok {
				mod.InitialVersion = s
			}
		}
		if v, ok := m["bootstrap_sha"]; ok {
			if s, ok := p.text(v, key+".bootstrap_sha"); ok {
				if hexString.MatchString(s) {
					mod.BootstrapSHA = s
				} else {
					p.fail(v, key+".bootstrap_sha", "must be a hexadecimal commit id, not %q", s)
				}
			}
		}
		if v, ok := m["float_major"]; ok {
			mod.FloatMajor = p.boolean(v, key+".float_major")
		}
		if v, ok := m["latest"]; ok {
			mod.NeverLatest = !p.boolean(v, key+".latest")
		}
		p.language(m, key, &mod, item)
		cfg.Modules = append(cfg.Modules, mod)
	}
}

// language reads the language and distribution of a module and checks that
// the pair is one [Distributions] lists. The distribution is the language's
// default when the module sets none.
func (p *parser) language(m map[string]*yaml.Node, key string, mod *Module, item *yaml.Node) {
	langNode, ok := m["language"]
	if !ok {
		p.fail(item, key+".language", "is required")
		return
	}
	lang, ok := p.text(langNode, key+".language")
	if !ok {
		return
	}
	set, known := Distributions[lang]
	if !known {
		p.fail(langNode, key+".language", "unknown language %q: use one of %s", lang, strings.Join(languageNames(), ", "))
		return
	}
	mod.Language = lang
	mod.Distribution = set.Default
	v, ok := m["distribution"]
	if !ok {
		return
	}
	dist, ok := p.text(v, key+".distribution")
	if !ok {
		return
	}
	if !slices.Contains(set.Supported, dist) {
		p.fail(v, key+".distribution", "%q is not supported for %s; supported: %s: %s", dist, lang, lang, strings.Join(set.Supported, ", "))
		return
	}
	mod.Distribution = dist
	mod.DistributionDeclared = true
}

// languageNames lists the declarable languages in a stable order.
func languageNames() []string {
	names := make([]string, 0, len(Distributions))
	for name := range Distributions {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func defaultTagPrefix(path string) string {
	if path == "." {
		return ""
	}
	return path + "/"
}

// withTrailingSlash writes a tag prefix the way [Module.TagPrefix] holds it:
// "libs/a" and "libs/a/" both name the prefix "libs/a/", and "" stays bare.
func withTrailingSlash(prefix string) string {
	if prefix == "" || strings.HasSuffix(prefix, "/") {
		return prefix
	}
	return prefix + "/"
}

// crossChecks validates what refers to the module list: every bump_on entry
// names a listed module, and no exclude covers one.
func (p *parser) crossChecks() {
	for _, r := range p.refs {
		if !slices.Contains(p.listed, r.path) {
			p.fail(r.node, r.key, "%q is not a listed module", r.path)
		}
	}
	for _, x := range p.excludes {
		for _, path := range p.listed {
			if within(path, x.path) {
				p.fail(x.node, x.key, "excludes the listed module %q", path)
			}
		}
	}
}

// within reports whether path is dir or lies beneath it. "." contains every
// path.
func within(path, dir string) bool {
	return dir == "." || path == dir || strings.HasPrefix(path, dir+"/")
}
