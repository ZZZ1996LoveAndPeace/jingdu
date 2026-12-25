#!/bin/bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

export PATH="/home/zzz/.local/go/bin:/home/zzz/.local/node/bin:${PATH}"

GO="${GO:-go}"
FNPACK="${FNPACK:-fnpack}"
ARCH="${ARCH:-x86}"

if ! command -v "${GO}" >/dev/null 2>&1 && [ ! -x "${GO}" ]; then
    echo "error: Go not found (GO=${GO})" >&2
    exit 1
fi
if ! command -v "${FNPACK}" >/dev/null 2>&1 && [ ! -x "${FNPACK}" ]; then
    echo "error: fnpack not found (FNPACK=${FNPACK})" >&2
    exit 1
fi

MANIFEST="${SCRIPT_DIR}/manifest"
MANIFEST_BAK="$(mktemp)"
cp "${MANIFEST}" "${MANIFEST_BAK}"
restore_manifest() { cp "${MANIFEST_BAK}" "${MANIFEST}"; rm -f "${MANIFEST_BAK}"; }
trap restore_manifest EXIT

echo "==> Building embedded Web UI ..."
cd "${PROJECT_ROOT}/web"
npm run build

mkdir -p "${SCRIPT_DIR}/app/server" "${SCRIPT_DIR}/app/www"

build_one() {
    local platform="$1" goarch="$2" out_name="$3"
    echo "==> Building jingdu-server (linux/${goarch}) for fnOS platform=${platform} ..."
    cd "${PROJECT_ROOT}"
    CGO_ENABLED=0 GOOS=linux GOARCH="${goarch}" \
        "${GO}" build -trimpath -ldflags="-s -w" \
        -o "${SCRIPT_DIR}/app/server/jingdu-server" ./cmd/reader

    cp "${MANIFEST_BAK}" "${MANIFEST}"
    sed -i.bak -E "s/^(platform[[:space:]]*=[[:space:]]*).*/\1${platform}/" "${MANIFEST}"
    rm -f "${MANIFEST}.bak"

    cd "${SCRIPT_DIR}"
    echo "==> Packaging fpk (fnpack build --nosign) ..."
    "${FNPACK}" build --nosign

    if [ "${out_name}" != "jingdu.fpk" ]; then
        mv -f "${SCRIPT_DIR}/jingdu.fpk" "${SCRIPT_DIR}/${out_name}"
    fi
    ls -lh "${SCRIPT_DIR}/${out_name}"
}

case "${ARCH}" in
    x86) build_one x86 amd64 jingdu.fpk ;;
    arm) build_one arm arm64 jingdu-arm64.fpk ;;
    all)
        build_one x86 amd64 jingdu.fpk
        mv -f "${SCRIPT_DIR}/jingdu.fpk" "${SCRIPT_DIR}/.jingdu-x86.fpk.tmp"
        build_one arm arm64 jingdu-arm64.fpk
        mv -f "${SCRIPT_DIR}/.jingdu-x86.fpk.tmp" "${SCRIPT_DIR}/jingdu.fpk"
        ls -lh "${SCRIPT_DIR}/jingdu.fpk" "${SCRIPT_DIR}/jingdu-arm64.fpk"
        ;;
    *)
        echo "error: ARCH must be x86, arm or all (got: ${ARCH})" >&2
        exit 1
        ;;
esac

echo "==> Done"
