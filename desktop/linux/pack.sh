#!/usr/bin/env bash
# Makes the packages for Linux in desktop/target/linux: a .deb and an .rpm with everything, and an
# archive with the two programs that need no window. Those are linked statically, so that they run on
# any distribution. Needs musl-tools, and what Tauri needs.
set -euo pipefail
cd "$(dirname "$0")/.."

arch=$(uname -m)
version=$(sed -n 's/^version = "\(.*\)"/\1/p' ui/src-tauri/Cargo.toml)
out=$PWD/target/linux
rm -rf "$out" ui/src-tauri/target/release/bundle
mkdir -p "$out"

(cd ui && npx tauri build)
cp ui/src-tauri/target/release/bundle/{deb/*.deb,rpm/*.rpm} "$out"

rustup target add "$arch-unknown-linux-musl"
cargo build --release --target "$arch-unknown-linux-musl"
tar -czf "$out/platrium-$version-linux-$arch.tar.gz" --owner=0 --group=0 \
  -C "target/$arch-unknown-linux-musl/release" platrium platrium-agent -C "$PWD/.." LICENSE
ls -l "$out"
