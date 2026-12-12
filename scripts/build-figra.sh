#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
FIGRA_DIR="${FIGRA_DIR:-$(cd "$ROOT_DIR/.." && pwd)/figra}"

if [ ! -d "$FIGRA_DIR" ]; then
  echo "figra repo not found at $FIGRA_DIR (clone figra alongside folio or set FIGRA_DIR=/path/to/figra)" >&2
  exit 1
fi

(
  cd "$FIGRA_DIR"
  cargo build --package figra-abi --target wasm32-unknown-unknown --profile wasm-release
)

OUT_DIR="$ROOT_DIR/internal/mathfmt"
mkdir -p "$OUT_DIR"
cp "$FIGRA_DIR/target/wasm32-unknown-unknown/wasm-release/figra_abi.wasm" "$OUT_DIR/figra_abi.wasm"
ls -lh "$OUT_DIR/figra_abi.wasm"
