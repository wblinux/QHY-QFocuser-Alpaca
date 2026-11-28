#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

GO_BIN="${GO_BIN:-$(command -v go || echo /home/ubuntu/.local/go/bin/go)}"
VERSION="${1:-$(grep -oE 'DriverVersion = "[^"]+"' internal/alpaca/server.go | cut -d'"' -f2)}"
TAG="v${VERSION#v}"

echo "==> [1/4] Building Windows x64 Desktop Application (${TAG})..."
mkdir -p dist
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 "$GO_BIN" build \
  -trimpath -ldflags="-s -w -H=windowsgui" \
  -o dist/QHY-QFocuser-Desktop.exe ./cmd/qfocuser-alpaca

echo "==> [2/4] Embedding compressed payload & building Native Windows Setup Wizard (${TAG})..."
cleanup_payload() {
  rm -f cmd/qfocuser-setup/payload/app.exe.gz cmd/qfocuser-setup/payload/README.md
}
trap cleanup_payload EXIT

gzip -9 -n -c dist/QHY-QFocuser-Desktop.exe > cmd/qfocuser-setup/payload/app.exe.gz
cp README.md cmd/qfocuser-setup/payload/README.md

SETUP_EXE="dist/QHY-QFocuser-Setup-${TAG}-x64.exe"
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 "$GO_BIN" build \
  -trimpath -ldflags="-s -w -H=windowsgui" \
  -o "$SETUP_EXE" ./cmd/qfocuser-setup

cleanup_payload
trap - EXIT

echo "==> [3/4] Packaging Portable Green ZIP (${TAG})..."
PORTABLE_ZIP="dist/QHY-QFocuser-Desktop-${TAG}-portable-win-x64.zip"
rm -f "$PORTABLE_ZIP"
python3 - "$TAG" "$PORTABLE_ZIP" <<'PY'
import hashlib, os, sys, zipfile

port_zip = sys.argv[2]
exe_path = "dist/QHY-QFocuser-Desktop.exe"
readme_path = "README.md"

def sha256_file(p):
    h = hashlib.sha256()
    with open(p, "rb") as f:
        for chunk in iter(lambda: f.read(65536), b""):
            h.update(chunk)
    return h.hexdigest()

sums = f"{sha256_file(exe_path)}  QHY-QFocuser-Desktop.exe\n{sha256_file(readme_path)}  README.md\n"
with zipfile.ZipFile(port_zip, "w", zipfile.ZIP_DEFLATED, compresslevel=9) as zf:
    zf.write(exe_path, "QHY-QFocuser-Desktop/QHY-QFocuser-Desktop.exe")
    zf.write(readme_path, "QHY-QFocuser-Desktop/README.md")
    zf.writestr("QHY-QFocuser-Desktop/SHA256SUMS.txt", sums)
PY

echo "==> [4/4] Generating SHA256SUMS.txt..."
(cd dist && sha256sum "QHY-QFocuser-Setup-${TAG}-x64.exe" "QHY-QFocuser-Desktop-${TAG}-portable-win-x64.zip" "QHY-QFocuser-Desktop.exe" > SHA256SUMS.txt)
cat dist/SHA256SUMS.txt
echo "==> Done! Artifacts written to dist/"
