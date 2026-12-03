#!/usr/bin/env bash
# Test Docker multi-platform build for Dockerfile.frontend-artifact (linux/amd64, 386, arm64/v8)
# Note: arm/v7 and arm/v6 use Dockerfile.prebuilt with cross-compiled static binaries in CI.
# Requires: frontend_dist/ (or builds it from frontend/)

set -euo pipefail
cd "$(dirname "$0")"

echo "==> Preparing frontend_dist..."
if [ ! -d "frontend_dist" ] || [ -z "$(ls -A frontend_dist 2>/dev/null)" ]; then
  echo "Building frontend..."
  (cd frontend && npm ci --prefer-offline --no-audit && npm run build)
  rm -rf frontend_dist
  mkdir -p frontend_dist
  cp -R frontend/dist/. frontend_dist/
  echo "frontend_dist ready."
else
  echo "frontend_dist exists, skipping frontend build."
fi

PLATFORMS="${PLATFORMS:-linux/amd64,linux/386,linux/arm64/v8}"
CRONET_RELEASE="${CRONET_RELEASE:-latest}"
echo "==> Testing Docker build for: $PLATFORMS"
docker buildx build \
  --platform "$PLATFORMS" \
  -f Dockerfile.frontend-artifact \
  --build-arg "CRONET_RELEASE=${CRONET_RELEASE}" \
  --progress=plain \
  . 2>&1 | tee docker-build-test.log

echo "==> Done. Check docker-build-test.log for full output."
