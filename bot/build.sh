#!/usr/bin/env bash
# Builds the two clients compared in the study, in the Go image:
#   bin/quotebench-v1.64.0  sdk-go v1.64.0 as released
#   bin/quotebench-pr390    sdk-go v1.64.0 + patches/sdk-go-pr390.patch (InjectiveLabs/sdk-go#390)
set -euo pipefail
cd "$(dirname "$0")"
GO_IMAGE="golang:1.27.4"
mkdir -p bin
rm -rf .sdk-go-pr390
git clone -q --depth 1 --branch v1.64.0 https://github.com/InjectiveLabs/sdk-go .sdk-go-pr390
git -C .sdk-go-pr390 apply ../patches/sdk-go-pr390.patch
sed 's#^\(\s*github.com/InjectiveLabs/sdk-go\) => .*#\1 => ./.sdk-go-pr390#' go.mod > go.pr390.mod
cp go.sum go.pr390.sum
docker run --rm -v "$PWD:/b" -v injgomod:/go/pkg/mod -v injgocache:/root/.cache/go-build -w /b "$GO_IMAGE" bash -c '
  set -e
  go vet ./...
  go build -o bin/quotebench-v1.64.0 .
  go build -modfile=go.pr390.mod -o bin/quotebench-pr390 .'
ls -la bin
