#!/usr/bin/env bash
set -euo pipefail
repo_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
verification_dir="$(mktemp -d "${TMPDIR:-/tmp}/sub2api-cache-simplification.XXXXXX")"
trap 'rm -rf -- "$verification_dir"' EXIT
export CACHE_SIMPLIFICATION_ROUNDTRIP="$verification_dir/editor-roundtrip.json"
(
  cd "$repo_dir/frontend"
  pnpm exec vitest run src/views/admin/__tests__/cacheSimplificationRoundTrip.spec.ts src/views/admin/__tests__/cacheStrategyEditor.spec.ts src/components/admin/__tests__/CacheConfigModules.spec.ts src/views/admin/__tests__/CacheStrategiesView.interactions.spec.ts
)
(
  cd "$repo_dir/backend"
  GOMAXPROCS=4 go test -p 2 -tags unit ./internal/service -run '^TestCacheSimplification' -count=1 -timeout 6m
)
