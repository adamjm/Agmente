#!/usr/bin/env bash
# Build or test the iOS app on a low-memory Mac (8 GB).
# Usage: scripts/app-lowmem.sh [build|test]
# JOBS (default 3) and SIM (default "iPhone 17") can be overridden.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

mode="${1:-build}"
case "$mode" in
  build) action=(build) ;;
  # Unit tests only; UI tests need their own simulator clone and more memory.
  test) action=(test -only-testing:ACPCodeTests) ;;
  *) echo "usage: $0 [build|test]" >&2; exit 2 ;;
esac

exec xcodebuild -project ACPCode.xcodeproj -scheme ACPCode \
  -destination "platform=iOS Simulator,name=${SIM:-iPhone 17}" \
  -jobs "${JOBS:-3}" \
  -parallel-testing-enabled NO \
  COMPILER_INDEX_STORE_ENABLE=NO \
  "${action[@]}"
