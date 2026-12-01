#!/usr/bin/env bash
# Spike: can go.sum lines for a workspace module version be computed before
# its tag exists, and can a dependent build with GOWORK=off against that
# version before it is published? See README.md for the scenario and
# RESULTS.md for a recorded run.
#
# Needs only `go` and `git`. Everything happens under a temporary directory;
# no global git or Go configuration is read or written. Exits 0 when every
# check holds.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
work="$(mktemp -d "${TMPDIR:-/tmp}/gosumspike.XXXXXX")"
cleanup() { chmod -R u+w "$work" 2>/dev/null || true; rm -rf "$work"; }
if [[ "${KEEP:-}" != 1 ]]; then trap cleanup EXIT; else echo "keeping $work"; fi

# The tool is built with the caller's own Go environment, before the scenario
# isolates everything below.
go -C "$here" build -o "$work/gosumspike" .
spike="$work/gosumspike"

# ---------------------------------------------------------------------------
# Isolation.
#
# The module paths carry a ".git" VCS qualifier (example.com/repo.git/...), so
# GOPROXY=direct goes straight to git at https://example.com/repo.git instead
# of asking example.com for a go-get meta tag. A private gitconfig rewrites
# that URL, with and without the ".git" the go command strips when it probes,
# to a local bare repository. The qualifier changes nothing about
# how zips or hashes are built: it is part of the module path, which both the
# local computation and the go command use.
# ---------------------------------------------------------------------------
repo_path="example.com/repo.git"
cat >"$work/gitconfig" <<EOF
[user]
	name = Spike
	email = spike@example.com
[init]
	defaultBranch = main
[commit]
	gpgsign = false
[tag]
	gpgsign = false
[protocol "file"]
	allow = always
[url "file://$work/remote.git"]
	insteadOf = https://$repo_path
	insteadOf = https://${repo_path%.git}
EOF
# The go command lets git use only https, ssh and a few others unless
# GIT_ALLOW_PROTOCOL says otherwise; the rewritten URL needs file.
export GIT_CONFIG_GLOBAL="$work/gitconfig" GIT_CONFIG_NOSYSTEM=1 GIT_ALLOW_PROTOCOL=https:file
export GOENV=off GOTOOLCHAIN=local GOWORK=off GOFLAGS=-modcacherw
export GONOSUMDB="$repo_path" GOPRIVATE= GONOPROXY= GOINSECURE=
export GOMODCACHE="$work/modcache-unused"

say() { printf '\n== %s\n' "$*"; }
show() { sed "s#$work#<work>#g"; }

declare -a check_names=() check_results=()
check() { # check <name> <expected> <actual>
	local result=FAIL
	[[ "$2" == "$3" ]] && result=PASS
	check_names+=("$1")
	check_results+=("$result")
	printf '  [%s] %s\n' "$result" "$1"
	if [[ "$result" == FAIL ]]; then printf '      expected: %s\n      actual:   %s\n' "$2" "$3"; fi
}
check_cmd() { # check_cmd <name> <command...>; passes when the command succeeds
	local name="$1"; shift
	if "$@" >"$work/last.log" 2>&1; then check "$name" ok ok
	else check "$name" ok "failed (output below)"; show <"$work/last.log" | sed 's/^/      | /'; fi
}

# ---------------------------------------------------------------------------
# 1. A repository with three modules.
#
#   LICENSE                  repo root licence; libs/a has none of its own
#   .gitattributes           export-ignore, export-subst and eol=crlf on
#                            files in libs/a
#   libs/other.txt           a file outside every module
#   libs/a                   library; carries the zip-rule edge cases
#     .gitignore             ignores ignored.txt
#     testdata/, vendor/, nested/ (its own go.mod), link.go (a symlink),
#     export-ignored.txt, export-subst.txt, crlf.txt
#   libs/c                   library with its own LICENSE
#   services/b               requires libs/a
# ---------------------------------------------------------------------------
say "create the repository"
git init -q --bare "$work/remote.git"
git init -q "$work/src"
src="$work/src"
cd "$src"
mkdir -p libs/a/testdata libs/a/vendor/example.com/v libs/a/nested libs/c services/b
printf 'Placeholder licence text for the spike.\n' >LICENSE
cat >.gitattributes <<'EOF'
libs/a/export-ignored.txt export-ignore
libs/a/export-subst.txt export-subst
libs/a/crlf.txt text eol=crlf
EOF
printf 'not part of any module\n' >libs/other.txt

printf 'module %s/libs/a\n\ngo 1.22\n' "$repo_path" >libs/a/go.mod
cat >libs/a/a.go <<'EOF'
package a

// Greeting returns a greeting.
func Greeting() string { return "hello" }
EOF
printf 'fixture\n' >libs/a/testdata/fixture.txt
printf 'package v\n' >libs/a/vendor/example.com/v/v.go
printf 'module %s/libs/a/nested\n\ngo 1.22\n' "$repo_path" >libs/a/nested/go.mod
printf 'package nested\n' >libs/a/nested/n.go
printf 'export-ignore in .gitattributes\n' >libs/a/export-ignored.txt
printf 'commit $Format:%%H$\n' >libs/a/export-subst.txt
printf 'one\ntwo\n' >libs/a/crlf.txt
ln -s a.go libs/a/link.go
printf 'ignored.txt\n' >libs/a/.gitignore

printf 'module %s/libs/c\n\ngo 1.22\n' "$repo_path" >libs/c/go.mod
printf 'package c\n\n// Name names the package.\nconst Name = "c"\n' >libs/c/c.go
printf 'Licence of libs/c.\n' >libs/c/LICENSE

printf 'module %s/services/b\n\ngo 1.22\n' "$repo_path" >services/b/go.mod
cat >services/b/main.go <<EOF
package main

import (
	"fmt"

	"$repo_path/libs/a"
)

func message() string { return a.Greeting() }

func main() { fmt.Println(message()) }
EOF
cat >services/b/main_test.go <<'EOF'
package main

import "testing"

func TestMessage(t *testing.T) {
	if message() == "" {
		t.Fatal("empty message")
	}
}
EOF
git add -A
git commit -qm "initial modules"
git remote add origin "https://$repo_path"
git tag libs/a/v0.1.0
git tag libs/c/v0.1.0
git push -q --atomic origin main libs/a/v0.1.0 libs/c/v0.1.0

# services/b takes libs/a v0.1.0 the ordinary way: from its tag, over git.
(cd services/b && export GOMODCACHE="$work/modcache-v010" GOPROXY=direct &&
	go get "$repo_path/libs/a@v0.1.0" && go mod tidy) 2>&1 | show
git add -A
git commit -qm "services/b requires libs/a v0.1.0"
git push -q origin main
echo "main: libs/a and libs/c at v0.1.0; services/b requires libs/a v0.1.0"

# ---------------------------------------------------------------------------
# 2. The release branch: a feature in libs/a used by services/b, a change in
#    libs/c, and the release commit that rewrites services/b's require line
#    to the untagged libs/a v0.2.0 with go.sum lines computed locally.
# ---------------------------------------------------------------------------
say "release branch: feature commits"
git switch -qc release
cat >>libs/a/a.go <<'EOF'

// Farewell returns a farewell.
func Farewell() string { return "goodbye" }
EOF
sed -i.bak 's/return a.Greeting()/return a.Greeting() + ", " + a.Farewell()/' services/b/main.go && rm services/b/main.go.bak
printf '\n// Version names the release line.\nconst Version = "two"\n' >>libs/c/c.go
git add -A
git commit -qm "feat: add a.Farewell and use it in services/b"

# Working-tree files git does not carry: one untracked, one ignored.
printf 'untracked\n' >libs/a/untracked.txt
printf 'ignored\n' >libs/a/ignored.txt

say "release commit: rewrite services/b to the untagged libs/a v0.2.0"
mkdir -p "$work/local"
(cd services/b && go mod edit -require="$repo_path/libs/a@v0.2.0")
"$spike" zip -src mirror -path "$repo_path/libs/a" -version v0.2.0 \
	-repo "$src" -rev HEAD -subdir libs/a -o "$work/local/a.release.zip"
"$spike" sum -path "$repo_path/libs/a" -version v0.2.0 \
	-zip "$work/local/a.release.zip" -mod libs/a/go.mod >"$work/local/a.sum"
grep -v "^$repo_path/libs/a " services/b/go.sum >"$work/b.go.sum" || true
cat "$work/local/a.sum" >>"$work/b.go.sum"
sort "$work/b.go.sum" >services/b/go.sum
echo "services/b/go.sum, computed before any v0.2.0 tag exists:"
sed 's/^/  /' services/b/go.sum
git add services/b
git commit -qm "chore: release libs/a v0.2.0, libs/c v0.2.0, services/b v0.2.0"
release_head="$(git rev-parse HEAD)"

# Local hashes for every released module, from the release branch head,
# four ways:
#   mirror  `git archive` the way the go command runs it (main.go createLikeGoCommand)
#   vcs     CreateFromVCS at the release head
#   dir     CreateFromDir over the working tree (untracked and ignored files present)
#   clean   CreateFromDir over a fresh clone of the release head
say "compute local hashes at the release head"
git clone -q --branch release "$src" "$work/clean"
for m in libs/a libs/c services/b; do
	n="${m##*/}"
	"$spike" zip -src mirror -path "$repo_path/$m" -version v0.2.0 -repo "$src" -rev "$release_head" -subdir "$m" -o "$work/local/$n.mirror.zip"
	"$spike" zip -src vcs -path "$repo_path/$m" -version v0.2.0 -repo "$src" -rev "$release_head" -subdir "$m" -o "$work/local/$n.vcs.zip"
	"$spike" zip -src dir -path "$repo_path/$m" -version v0.2.0 -dir "$src/$m" -o "$work/local/$n.dir.zip"
	"$spike" zip -src dir -path "$repo_path/$m" -version v0.2.0 -dir "$work/clean/$m" -o "$work/local/$n.clean.zip"
	for kind in mirror vcs dir clean; do
		"$spike" sum -path "$repo_path/$m" -version v0.2.0 -zip "$work/local/$n.$kind.zip" -mod "$src/$m/go.mod" >"$work/local/$n.$kind.sum"
	done
done

# ---------------------------------------------------------------------------
# 3. Question 2: services/b builds and tests with GOWORK=off against a
#    file:// proxy seeded with the untagged versions.
# ---------------------------------------------------------------------------
say "question 2: build the dependent against a seeded file:// proxy, before tagging"
proxy="$work/proxy"
for m in libs/a libs/c; do
	n="${m##*/}"
	"$spike" seed -proxy "$proxy" -path "$repo_path/$m" -version v0.2.0 \
		-zip "$work/local/$n.mirror.zip" -mod "$src/$m/go.mod"
done
(cd "$proxy" && find . -type f | sort | sed 's/^/  /')
q2_env=(env GOMODCACHE="$work/modcache-seeded" GOFLAGS="-mod=mod -modcacherw"
	GOPROXY="file://$proxy,https://proxy.golang.org")
if git ls-remote --tags origin | grep -q v0.2.0; then check "no v0.2.0 tag exists yet" none present
else check "no v0.2.0 tag exists yet" none none; fi
check_cmd "services/b: go build ./... (GOWORK=off, seeded proxy)" "${q2_env[@]}" go -C services/b build ./...
check_cmd "services/b: go test ./... (GOWORK=off, seeded proxy)" "${q2_env[@]}" go -C services/b test ./...
check_cmd "services/b: go.mod and go.sum unchanged by the build" git diff --exit-code -- services/b

# ---------------------------------------------------------------------------
# 4. Squash-merge the release branch and tag all three modules on the merge
#    commit, in one atomic push.
# ---------------------------------------------------------------------------
say "squash-merge and tag"
git switch -q main
git merge -q --squash release >/dev/null
git commit -qm "chore: release (squash)"
merge="$(git rev-parse HEAD)"
git tag libs/a/v0.2.0 && git tag libs/c/v0.2.0 && git tag services/b/v0.2.0
git push -q --atomic origin main libs/a/v0.2.0 libs/c/v0.2.0 services/b/v0.2.0
git ls-remote --tags origin | sed "s/^/  /"
same=yes
for t in libs/a/v0.2.0 libs/c/v0.2.0 services/b/v0.2.0; do
	[[ "$(git rev-parse "$t^{commit}")" == "$merge" ]] || same=no
done
check "all v0.2.0 tags point at the one squash commit" yes "$same"
check "squash commit differs from the release head hashed above" yes "$([[ "$merge" != "$release_head" ]] && echo yes || echo no)"

# ---------------------------------------------------------------------------
# 5. Question 1 and 3: what GOPROXY=direct reports once the tags exist, next
#    to the hashes computed before.
# ---------------------------------------------------------------------------
say "questions 1 and 3: GOPROXY=direct after tagging"
mkdir -p "$work/outside"
field() { sed -n "s/^[[:space:]]*\"$1\": \"\(.*\)\",\{0,1\}$/\1/p" "$2"; }
printf '\n  %-11s %-6s %-46s %-46s\n' module kind "h1 (zip)" "h1 (go.mod)"
for m in libs/a libs/c services/b; do
	n="${m##*/}"
	(cd "$work/outside" && GOMODCACHE="$work/modcache-direct" GOPROXY=direct \
		go mod download -json "$repo_path/$m@v0.2.0") >"$work/$n.direct.json"
	d_zip="$(field Sum "$work/$n.direct.json")"
	d_mod="$(field GoModSum "$work/$n.direct.json")"
	cp "$(field Zip "$work/$n.direct.json")" "$work/local/$n.direct.zip"
	printf '  %-11s %-6s %-46s %-46s\n' "$m" direct "$d_zip" "$d_mod"
	for kind in mirror vcs clean dir; do
		l_zip="$(awk 'NR==1{print $3}' "$work/local/$n.$kind.sum")"
		l_mod="$(awk 'NR==2{print $3}' "$work/local/$n.$kind.sum")"
		printf '  %-11s %-6s %-46s %-46s\n' "" "$kind" "$l_zip" "$l_mod"
		eval "${n}_${kind}_zip='$l_zip' ${n}_${kind}_mod='$l_mod'"
	done
	eval "${n}_direct_zip='$d_zip' ${n}_direct_mod='$d_mod'"
done
echo
for n in a c b; do
	m="$(case $n in a) echo libs/a;; c) echo libs/c;; b) echo services/b;; esac)"
	eval "dz=\$${n}_direct_zip dm=\$${n}_direct_mod mz=\$${n}_mirror_zip mm=\$${n}_mirror_mod"
	check "$m: mirror zip h1 equals direct h1" "$dz" "$mz"
	check "$m: local go.mod h1 equals direct go.mod h1" "$dm" "$mm"
done
check "libs/a: the go.sum line committed before tagging equals direct" "$a_direct_zip" \
	"$(awk 'NR==1{print $3}' "$work/local/a.sum")"
# CreateFromVCS runs `git archive` in the source repository, where
# export-ignore and export-subst take effect; the go command disables both.
check "libs/c: CreateFromVCS h1 equals direct h1 (no export attributes)" "$c_direct_zip" "$c_vcs_zip"
check "libs/a: CreateFromVCS h1 differs from direct h1 (export attributes)" differs \
	"$([[ "$a_vcs_zip" != "$a_direct_zip" ]] && echo differs || echo equal)"
# CreateFromDir: equal only where the module has its own LICENSE and no
# export-ignore entries, and only over a tree holding exactly the committed files.
check "libs/c: CreateFromDir (clean clone) h1 equals direct h1" "$c_direct_zip" "$c_clean_zip"
check "libs/a: CreateFromDir (clean clone) h1 differs from direct h1" differs \
	"$([[ "$a_clean_zip" != "$a_direct_zip" ]] && echo differs || echo equal)"
check "libs/a: CreateFromDir (working tree) h1 differs from direct h1" differs \
	"$([[ "$a_dir_zip" != "$a_direct_zip" ]] && echo differs || echo equal)"

say "question 3: libs/a zip contents"
for kind in direct mirror vcs clean dir; do "$spike" ls -zip "$work/local/a.$kind.zip" >"$work/local/a.$kind.ls"; done
echo "  direct (go mod download, GOPROXY=direct):"
sed 's/^/    /' "$work/local/a.direct.ls"
for kind in mirror vcs clean dir; do
	echo "  $kind vs direct ('+' only in $kind, '-' only in direct):"
	delta="$(diff "$work/local/a.direct.ls" "$work/local/a.$kind.ls" | sed -n 's/^</    -/p; s/^>/    +/p' || true)"
	echo "${delta:-    (same file list)}"
done
# Contents of the attribute-sensitive files, as `od -c` shows them.
for f in export-subst.txt crlf.txt; do
	for kind in direct mirror vcs; do
		printf '  %-17s %-7s %s\n' "$f" "$kind" \
			"$("$spike" cat -zip "$work/local/a.$kind.zip" -name "$f" | od -An -c | tr -s ' ' | tr -d '\n')"
	done
done
check "libs/a: mirror file list equals direct" "$(cat "$work/local/a.direct.ls")" "$(cat "$work/local/a.mirror.ls")"

# ---------------------------------------------------------------------------
# 6. Question 4: after the tags exist, a fresh clone builds services/b with
#    GOPROXY=direct and the go.sum committed before the tags existed.
# ---------------------------------------------------------------------------
say "question 4: fresh clone, GOPROXY=direct, go.sum as committed before tagging"
git clone -q "https://$repo_path" "$work/consumer"
direct_env=(env GOMODCACHE="$work/modcache-consumer" GOPROXY=direct GOFLAGS="-mod=readonly -modcacherw")
check_cmd "services/b: go build ./... (GOPROXY=direct, -mod=readonly)" "${direct_env[@]}" go -C "$work/consumer/services/b" build ./...
check_cmd "services/b: go test ./... (GOPROXY=direct, -mod=readonly)" "${direct_env[@]}" go -C "$work/consumer/services/b" test ./...
check_cmd "services/b: go mod verify" "${direct_env[@]}" go -C "$work/consumer/services/b" mod verify

# ---------------------------------------------------------------------------
say "summary"
failed=0
for i in "${!check_names[@]}"; do
	printf '  %-4s  %s\n' "${check_results[$i]}" "${check_names[$i]}"
	[[ "${check_results[$i]}" == PASS ]] || failed=$((failed + 1))
done
printf '\n%d checks, %d failed\n' "${#check_names[@]}" "$failed"
[[ "$failed" == 0 ]]
