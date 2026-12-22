#!/usr/bin/env bash
# Builds the static site (GitHub Pages) into ./site: web/index.html, the files in web/static
# and fsmx.wasm compiled from cmd/fsmx-wasm with TinyGo.
#
#   build/site.sh            needs tinygo 0.45 or later on PATH
#   OUT=dir build/site.sh    build somewhere else
#   TAGS=fsmxpanic           test build with a /panic route (build/browser-test.mjs)
#
# Flags, chosen by measurement (see README, "Hosted version"):
#   -opt=2            fastest code; -opt=s/z are 25-30% smaller but up to 2x slower at layout
#   -gc=boehm         9x faster than the default collector on layouts with a large heap
#   -scheduler=none   no goroutines are used; avoids asyncify, which slows every call
#   -stack-size=8MB   layouts recurse deeply: 1000 states need ~150 KB, the default is 64 KB
set -euo pipefail
cd "$(dirname "$0")/.."
OUT=${OUT:-site}

command -v tinygo >/dev/null || { echo "tinygo not found: https://tinygo.org/getting-started/install/" >&2; exit 1; }
rm -rf "$OUT"
mkdir -p "$OUT"

tinygo build -target=wasip1 -buildmode=c-shared -scheduler=none -gc=boehm -opt=2 -no-debug \
  -stack-size=8MB ${TAGS:+-tags=$TAGS} -o "$OUT/fsmx.wasm" ./cmd/fsmx-wasm

cp web/static/*.js "$OUT/"
mkdir -p "$OUT/fonts" && cp web/fonts/*.woff2 "$OUT/fonts/"
touch "$OUT/.nojekyll"

# fsmx.wasm contains elk-go (EPL-2.0), Go's standard library, TinyGo's runtime and the Boehm
# collector: ship their notices with it.
L="$OUT/licenses"
mkdir -p "$L/elk-go"
cp vendor/github.com/d2lang/elk-go/LICENSE* vendor/github.com/d2lang/elk-go/NOTICE* "$L/elk-go/"
cp "$(go env GOROOT)/LICENSE" "$L/go-LICENSE"
cp web/fonts/LICENSE-*.txt "$L/"
cp "$(tinygo env TINYGOROOT)/lib/bdwgc/LICENSE" "$L/bdwgc-LICENSE"
cat > "$L/README.txt" <<TXT
fsmx.wasm is built from:
- fsmx: https://github.com/${GITHUB_REPOSITORY:-kashari/fsmx} (this site's source)
- elk-go v0.3.2, EPL-2.0: elk-go/. Source: https://github.com/d2lang/elk-go and vendor/ in this repository
- The Go standard library, BSD-3-Clause: go-LICENSE
- The TinyGo runtime, BSD-3-Clause: https://github.com/tinygo-org/tinygo/blob/release/LICENSE
- The Boehm-Demers-Weiser garbage collector, MIT-style: bdwgc-LICENSE

fonts/ holds subsets of Inter and JetBrains Mono, SIL Open Font License 1.1:
LICENSE-Inter.txt and LICENSE-JetBrainsMono.txt.
TXT

# One version for every file, so a browser never mixes files from two deploys.
V=$(cat "$OUT/fsmx.wasm" "$OUT"/*.js "$OUT"/fonts/* web/index.html | sha256sum | cut -c1-12)
sed -i "s/__V__/$V/g" "$OUT"/*.js

# The page is the one the local server embeds, plus the hosted backend and a policy that
# keeps everything on this origin: the configurations you open cannot be sent anywhere.
CSP="default-src 'self'; script-src 'self' 'unsafe-inline' 'wasm-unsafe-eval'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; connect-src 'self'; worker-src 'self'; base-uri 'none'; form-action 'none'"
HEAD="<meta http-equiv=\"Content-Security-Policy\" content=\"$CSP\"><script>self.fsmxStatic=import('./static.js?v=$V')</script>"
grep -q '<title>fsmx</title>' web/index.html || { echo "web/index.html: <title>fsmx</title> not found" >&2; exit 1; }
sed "s#<title>fsmx</title>#<title>fsmx</title>$HEAD#" web/index.html > "$OUT/index.html"

ls -l "$OUT" | awk 'NR>1{printf "  %-14s %8.1f KB\n", $9, $5/1024}'
echo "gzip of fsmx.wasm: $(gzip -9 -c "$OUT/fsmx.wasm" | wc -c | awk '{printf "%.0f KB", $1/1024}')  version $V"
