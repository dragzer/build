#!/usr/bin/env bash
# Build the egui dev console and stage the exe into build/bin (alongside
# dzb.exe). Air/Vite configs are generated per run under state/.gen.
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
BUILD_DIR="$(cd "$HERE/../.." && pwd)"
BIN_DIR="$BUILD_DIR/bin"
TARGET_DIR="$BIN_DIR/.dev-gui-target"

CARGO_TARGET_DIR="$TARGET_DIR" cargo build --release --offline --manifest-path "$HERE/Cargo.toml"
EXE="$TARGET_DIR/release/dev-gui.exe"

cp "$EXE" "$BIN_DIR/dev-gui.exe"
echo "staged: $BIN_DIR/dev-gui.exe"
