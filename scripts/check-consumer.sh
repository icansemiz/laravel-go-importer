#!/usr/bin/env bash
# Run the README test against a module archive, outside any Go workspace.
set -euo pipefail
export GOWORK=off
module=github.com/icansemiz/laravel-go-importer
root=$(git rev-parse --show-toplevel)
cd "$root"
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
version=${1:-}
if [[ -z "$version" ]]; then
    version=v0.0.0-check-$(git rev-parse --short=12 HEAD)
    proxy="$work/proxy/$module/@v"
    mkdir -p "$proxy"
    git archive --format=zip --prefix="$module@$version/" -o "$proxy/$version.zip" HEAD -- . ':(exclude)examples/legacyreader'
    # Go hashes every zip entry but only regular files in the extracted tree.
    zip -qd "$proxy/$version.zip" '*/'
    git show HEAD:go.mod > "$proxy/$version.mod"
    printf '{"Version":"%s","Time":"%s"}\n' "$version" "$(git show -s --format=%cI HEAD)" > "$proxy/$version.info"
    printf '%s\n' "$version" > "$proxy/list"
    export GOPROXY="file://$work/proxy,file://$(go env GOMODCACHE)/cache/download"
    export GONOSUMDB="$module"
fi
export GOMODCACHE="$work/modcache"
export GOFLAGS=-modcacherw
mkdir -p "$work/app/tests/importer"
awk '/^package importer_test$/ {copy=1} /^```$/ && copy {exit} copy' README.md > "$work/app/tests/importer/importer_test.go"
cd "$work/app"
go mod init example.com/importdemo
go get "$module@$version"
go mod tidy
go mod verify
check_version() {
    local installed
    installed=$(go list -m -f '{{if not .Replace}}{{.Version}}{{end}}' "$module")
    test "$installed" = "$version"
}
check_version
go test -v -count=1 ./tests/importer -run '^TestStageCSV$' | tee "$work/output"
grep -q 'Staged 1 row with SKU 0007' "$work/output"

cp -R "$root/examples/legacyreader" "$work/reader"
cd "$work/reader"
go mod edit -dropreplace="$module" -require="$module@$version"
go mod tidy
check_version
go test -count=1 ./...
