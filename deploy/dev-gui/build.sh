#!/usr/bin/env bash
# Build the egui dev console and stage the exe + air configs into build/bin
# (alongside dzb.exe / devsync.exe).
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
BUILD_DIR="$(cd "$HERE/../.." && pwd)"
BIN_DIR="$BUILD_DIR/bin"
TARGET_DIR="$BIN_DIR/.dev-gui-target"

CARGO_TARGET_DIR="$TARGET_DIR" cargo build --release --offline --manifest-path "$HERE/Cargo.toml"
EXE="$TARGET_DIR/release/dev-gui.exe"

mkdir -p "$BIN_DIR/dev-gui/air"
cp "$EXE" "$BIN_DIR/dev-gui.exe"
# air/win and air/mac configs live in deploy/dev-gui/air; copy them next to the exe.
cp -R "$HERE/air/." "$BIN_DIR/dev-gui/air/"
echo "staged: $BIN_DIR/dev-gui.exe and $BIN_DIR/dev-gui/air/"
