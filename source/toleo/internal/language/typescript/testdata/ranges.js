// Writes ranges.json, the answers of npm's semver package that the range
// matcher is tested against. Run from this directory, with DIR a scratch
// directory outside the repository:
//
//   npm install --prefix DIR semver@7.8.6
//   NODE_PATH=DIR/node_modules node ranges.js > ranges.json
'use strict'

const semver = require('semver')

const ranges = [
  // Every operator, on releases and pre-releases.
  '1.2.3', '=1.2.3', 'v1.2.3', '=v1.2.3', '1.2.3-beta.2', '=1.2.3-beta.2',
  '>1.2.3', '>1.2.3-beta.2', '>=1.2.3', '>=1.2.3-beta.2', '<1.2.3', '<1.2.3-beta.2',
  '<=1.2.3', '<=1.2.3-beta.2', '^1.2.3', '^1.2.3-beta.2', '~1.2.3', '~1.2.3-beta.2',
  '~>1.2.3', '1.0.0 - 2.0.0', '1.2.3-beta.2 - 2.0.0', '1.0.0 - 1.2.3-beta.2',
  // Carets and tildes below 1.0.0.
  '^0.2.3', '^0.2.3-beta.2', '^0.0.3', '^0.0.3-beta.2', '^0.0.0', '^0.0', '^0.0.x',
  '^0.2', '^0', '^0.x', '~0.2.3', '~0.0.3', '~0', '~0.0',
  // Partial and wildcard versions.
  '1', '1.2', '1.x', '1.X', '1.*', '1.x.x', '1.2.x', '1.2.*', '*', 'x', 'X', '', 'x.x.x',
  '=1.2', 'v1', '>1', '>1.2', '>=1', '>=1.2', '<1', '<1.2', '<=1', '<=1.2',
  '>*', '<x', '>=*', '<=*', '^*', '~x', '^1', '^1.2', '^1.x', '~1', '~1.2', '~1.x',
  '^1.x.3', '^x.1', '1.2.x-beta', '^1.2.x-beta',
  // Hyphen ranges with partial ends.
  '1 - 2', '1.2 - 2.3', '1.2.3 - 2', '1.2.3 - 2.3', '1 - 2.3.4', '* - 2', '1 - *',
  'x - x', '1.x.3 - 2', 'v1.0.0 - v2.0.0', '1.0.0 - =2.0.0-rc.1', '0.0.0 - 1.0.0',
  // Spaces, || and combinations.
  '>=1.2.3 <2.0.0', '>1.0.0 <=1.2.3', '>=1.2.3-beta.2 <1.2.3', '<1.0.0 >2.0.0',
  '^1.2.3 <1.5.0', '>=1.2.3-alpha ^1.0.0', '>=2.0.0-alpha ^1.0.0', '1.x >=1.2.3',
  '^1.1.0 || ^1.2.0-beta.1', '>=1.0.0 || ^1.2.0-beta.1', '^1.0.0 || ^2.0.0',
  '1.2.3 || 2.x || >=3.1.0-rc.1', '^0.2.3||^1.0.0', '1.0.0 ||', '||', '<x || 1.2.3-beta.2',
  '* || 1.2.3-beta.2', '^1.2.3-beta.2 || x', '>=0.0.0 || 0.0.1-beta',
  '>=v0.0.0 || 0.0.1-beta', '>=0.0.0', '>=0.0.0-0', '>=0.0.0 1.2.3-beta.2',
  // Whitespace, prefixes and build metadata.
  '  >=  1.2.3   <  2.0.0  ', '> =1.2.3', '= 1.2.3', '^ 1.2.3', '~ 1.2.3', '~> 1.2.3', '~> >1.2.3', '= 1 - v 2', 'v x - = 2.0.0-rc.1',
  '~ > 1.2.3', '~= 1.2.3', '1.0.0 = 2.0.0', '^ v1.2.3', '>= v1.2.3', '^=1.2.3', '~v1.2', '>==1.2', '\t1.2.3\n',
  '1.2.3+build', '^1.2.3-beta.2+build.7', '>=1.2+x <2+y', '1.0.0+a - 2.0.0+b',
  // Pre-release precedence.
  '>1.0.0-alpha', '>1.0.0-alpha.1', '>1.0.0-alpha.beta', '>1.0.0-beta.2', '<1.0.0-rc.1',
  '>=1.0.0-0', '<=1.0.0-alpha-x',
]

const invalid = [
  'latest', 'beta', 'file:../a', 'link:../a', 'npm:a@^1.0.0', 'workspace:^1.0.0',
  'git+https://example.com/a.git', 'https://example.com/a.tgz', 'user/repo', './a',
  '1.2.3.4', '01.2.3', '1.02.3', '1.2.3-01', '1.2.3-', '1.2.3beta', '1.2-beta',
  '>', '>=', '^', '~', '1.2.3 -', '- 1.2.3', '1.2 -2', '1 - 2 - 3', '>=1 - 2',
  '1.x.3', '*.1', 'x.x.1', '>= = 1', '^ ~1', '^^1', '> v 1.2.3', 'v 1.2.3', 'v=1.2.3',
  '==1.2.3', '>==1.2.3', '== 1.1', 'v= 2', 'v 1.0.0 - 2', '1 - = 2.0.0', '=1.0.0 - 2.0.0', '1.0.0 - =2.0.0', '1.2.3 | 2.0.0', '1.2.3, 2.0.0',
  '>=1.2.3<2.0.0', '1.0.0 || latest', '99999999999999999999.0.0', '1 - 99999999999999999999',
  '99999999999999999999 - 1',
]

// versions returns the versions around each version that range names.
function versions (range) {
  const out = new Set(['0.0.0', '0.0.0-0', '10.0.0'])
  const named = range.matchAll(/(\d+)(?:\.(\d+))?(?:\.(\d+))?(-[0-9A-Za-z.-]+)?/g)
  for (const [, major, minor = 0, patch = 0, pre] of named) {
    const [M, m, p] = [+major, +minor, +patch]
    for (const v of [[M, m, p], [M, m, p + 1], [M, m + 1, 0], [M + 1, 0, 0]]) {
      out.add(v.join('.'))
      out.add(`${v.join('.')}-beta.2`)
    }
    if (p > 0) out.add(`${M}.${m}.${p - 1}`)
    if (pre) {
      for (const other of ['-0', '-alpha', '-alpha.1', '-beta.1', '-beta.11', '-rc.1', pre]) {
        out.add(`${M}.${m}.${p}${other}`)
      }
    }
  }
  return [...out]
}

const cases = []
for (const range of ranges) {
  if (semver.validRange(range) === null) throw new Error(`not a range: ${range}`)
  for (const version of versions(range)) {
    cases.push({ range, version, satisfies: semver.satisfies(version, range) })
  }
}
for (const range of invalid) {
  if (semver.validRange(range) !== null) throw new Error(`a range: ${range}`)
}
// A version's prefix and build metadata, and strings that are not versions.
for (const version of ['v1.2.3', '1.2.3+build', '1.2', '1', 'latest', '', '1.2.3-01', '01.2.3']) {
  cases.push({ range: '^1.0.0', version, satisfies: semver.satisfies(version, '^1.0.0') })
}

const lines = (list) => list.map((x) => `    ${JSON.stringify(x)}`).join(',\n')
process.stdout.write(`{\n  "cases": [\n${lines(cases)}\n  ],\n  "invalid": [\n${lines(invalid)}\n  ]\n}\n`)
