#!/bin/sh
# Assemble the auditor kit for verifier/cmd/intent-verify.
# Cross-compiles (stdlib only, CGO off), packages the byte-frozen fixture
# pair, self-verifies with the host-native binary, writes SHA256SUMS.
# Exit 0 ONLY if the good fixture verifies byte-exactly and the tampered
# fixture refutes.
#
# Build flags are load-bearing for reproducibility and are documented in
# verifier/KIT.md. All three are required for an auditor rebuilding from a
# source archive to land on the same bytes:
#   -trimpath          drops the builder's absolute checkout path
#   -buildvcs=false    drops git stamping, which is present in a checkout
#                      and absent from an extracted archive
#   -ldflags=-buildid= drops the build ID, whose action-ID component varies
#                      with the build directory even under -trimpath
# Measured 2026-08-16: without the last two, a checkout build and an archive
# build of identical source differ while agreeing on every content byte.
set -eu

cd "$(dirname "$0")/.."
SHA=$(git rev-parse --short HEAD)
KIT="dist/intent-verify-kit-$SHA"
BUILDFLAGS="-trimpath -buildvcs=false -ldflags=-buildid="
rm -rf "$KIT"
mkdir -p "$KIT/fixtures"

TARGETS="linux/amd64 linux/arm64 darwin/arm64 windows/amd64"
for target in $TARGETS; do
    GOOS=${target%/*}
    GOARCH=${target#*/}
    ext=""
    if [ "$GOOS" = "windows" ]; then
        ext=".exe"
    fi
    echo "build $GOOS/$GOARCH"
    # shellcheck disable=SC2086
    CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" \
        go build $BUILDFLAGS -o "$KIT/intent-verify-$GOOS-$GOARCH$ext" \
        ./verifier/cmd/intent-verify
done

# byte-frozen fixtures: plain cp, never rewrite
cp core/contract/feed/events-good.jsonl \
   core/contract/feed/events-tampered.jsonl \
   core/contract/feed/report-good.txt \
   core/contract/feed/report-tampered.txt \
   "$KIT/fixtures/"
cp verifier/KIT.md "$KIT/README.md"
# the kit is a distribution: this repository's license and notice go with it,
# and Go's license, since the binaries contain Go's runtime and library
cp LICENSE NOTICE "$KIT/"
cp "$(go env GOROOT)/LICENSE" "$KIT/LICENSE-go"
# Some of the Go files that the binaries are built from are other people's work,
# under notices that Go's license does not hold: the comments of each file that
# names another copyright, or the public domain, go with the kit. No pipe: sh
# sees the exit of its last command alone, and a short list would pass.
LIST="$KIT/.go-files"
for target in $TARGETS; do
    CGO_ENABLED=0 GOOS=${target%/*} GOARCH=${target#*/} go list -deps \
        -f '{{$d := .Dir}}{{range .GoFiles}}{{$d}}/{{.}}{{"\n"}}{{end}}{{range .SFiles}}{{$d}}/{{.}}{{"\n"}}{{end}}' \
        ./verifier/cmd/intent-verify
done > "$LIST.any"
tr '\\' '/' < "$LIST.any" > "$LIST.slash"
LC_ALL=C sort -u "$LIST.slash" > "$LIST"
awk '
    $0 == "" { next }
    {
        file = $0; text = ""; others = 0
        while ((got = (getline line < file)) > 0) {
            if (line ~ /^\/\//) text = text line "\n"
            if (tolower(line) ~ /copyright|public domain/ && line !~ /The Go Authors/) others = 1
        }
        if (got < 0) {
            print "FATAL: cannot read " file | "cat 1>&2"
            exit 1
        }
        close(file)
        sub(/^.*\/src\//, "", file)
        if (others) printf "==== %s\n%s\n", file, text
    }' "$LIST" > "$KIT/NOTICES-go"
rm -f "$LIST" "$LIST.any" "$LIST.slash"
for kind in 'copyright' 'public domain'; do
    if ! grep -qi "$kind" "$KIT/NOTICES-go"; then
        echo "FATAL: no '$kind' notice found in Go's sources" >&2
        exit 1
    fi
done
# VERSION records commit, toolchain AND flags: rebuild-to-same-hash requires
# all three (see the flag notes above).
printf 'commit %s\ntoolchain %s\nbuildflags %s\n' \
    "$SHA" "$(go env GOVERSION)" "$BUILDFLAGS" > "$KIT/VERSION"

# self-verify with the host-native binary
HOST_GOOS=$(go env GOOS)
HOST_GOARCH=$(go env GOARCH)
hostext=""
if [ "$HOST_GOOS" = "windows" ]; then
    hostext=".exe"
fi
BIN="$KIT/intent-verify-$HOST_GOOS-$HOST_GOARCH$hostext"

"$BIN" "$KIT/fixtures/events-good.jsonl" > "$KIT/.report-good.out"
diff "$KIT/.report-good.out" "$KIT/fixtures/report-good.txt"
if "$BIN" "$KIT/fixtures/events-tampered.jsonl" > "$KIT/.report-tampered.out"; then
    echo "FATAL: tampered fixture did NOT refute" >&2
    exit 1
fi
diff "$KIT/.report-tampered.out" "$KIT/fixtures/report-tampered.txt"
rm -f "$KIT/.report-good.out" "$KIT/.report-tampered.out"

# list files explicitly: a bare ./* glob would include the fixtures/ DIR
# and sha256sum errors on directories, killing the script under set -e
( cd "$KIT" && sha256sum intent-verify-* README.md LICENSE LICENSE-go NOTICE NOTICES-go VERSION fixtures/* > SHA256SUMS )
echo "kit OK: $KIT (good=VERIFIED byte-exact, tampered=refuted)"
