#!/bin/sh
# Moves a pip dir built for another Python/libc aside (its native modules shadow the image's); runs as root on an app-writable dir, so no symlink is followed and the stamp text is never trusted.
# usage: pip-abi-guard.sh <runtime-dir>   (GOCLAW_PY_ABI_TAG overrides the detected tag, for tests)
set -u

runtime_dir="${1:?usage: pip-abi-guard.sh <runtime-dir>}"
pip_dir="$runtime_dir/pip"
stamp="$pip_dir/.goclaw-abi"

[ -d "$pip_dir" ] || [ -L "$pip_dir" ] || exit 0

tag="${GOCLAW_PY_ABI_TAG:-$(python3 -c 'import sysconfig; print((sysconfig.get_config_var("EXT_SUFFIX") or "")[1:-3])' 2>/dev/null)}"
if [ -z "$tag" ]; then
  echo "pip-abi-guard: python3 not available, leaving $pip_dir as is"
  exit 0
fi

built_for=""
if [ -L "$pip_dir" ]; then
  built_for="unknown"
else
  if [ -L "$stamp" ] || { [ -e "$stamp" ] && { [ ! -f "$stamp" ] || [ ! -s "$stamp" ]; }; }; then
    rm -rf -- "$stamp"
  fi
  if [ -s "$stamp" ]; then
    built_for="$(head -n 1 "$stamp")"
  fi
  if [ -z "$built_for" ] || [ "$built_for" = "$tag" ]; then
    foreign="$(find "$pip_dir" -name '*.cpython-*-linux-*.so' ! -name "*.$tag.so" 2>/dev/null | head -n 1)"
    if [ -n "$foreign" ]; then
      built_for="$(basename "$foreign" | sed 's/.*\.\(cpython-[^.]*\)\.so$/\1/')"
    fi
  fi
  case "$built_for" in
    *[!A-Za-z0-9_.-]*) built_for="unknown" ;;
  esac
fi

if [ -n "$built_for" ] && [ "$built_for" != "$tag" ]; then
  stale="$runtime_dir/pip.stale-$built_for-$(date +%Y%m%d%H%M%S)"
  if [ -e "$stale" ] || [ -L "$stale" ]; then
    stale="$stale-$$"
  fi
  if mv "$pip_dir" "$stale" 2>/dev/null && mkdir "$pip_dir"; then
    echo "pip-abi-guard: quarantined $pip_dir (built for $built_for, this image is $tag) -> $stale; packages reinstall on demand"
  else
    echo "WARNING: pip-abi-guard: $pip_dir was built for $built_for but could not be moved aside; native imports may fail"
    exit 0
  fi
fi

if [ ! -e "$stamp" ] && [ ! -L "$stamp" ]; then
  (set -C; echo "$tag" > "$stamp") 2>/dev/null || true
fi
exit 0
