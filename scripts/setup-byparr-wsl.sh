#!/bin/sh
set -eu
task_root="${XDG_DATA_HOME:-$HOME/.local/share}/tmon-dev"
mkdir -p "$task_root"
if [ ! -x "$task_root/tools/bin/uv" ]; then
    python3 -m venv "$task_root/tools"
    "$task_root/tools/bin/pip" --disable-pip-version-check install uv
fi
if [ ! -d "$task_root/byparr/.git" ]; then
    git clone --depth 1 --branch v3.1.1 https://github.com/ThePhaseless/Byparr.git "$task_root/byparr"
fi
cd "$task_root/byparr"
# Keep the test installation reproducible; never switch an existing checkout silently.
if [ "$(git describe --tags --exact-match HEAD)" != "v3.1.1" ]; then
    echo 'Existing Byparr checkout is not v3.1.1; review it before continuing' >&2
    exit 1
fi
if [ "$(git rev-parse HEAD)" != "b041dd2998110fc61789ae65e2506bd5b79edba5" ]; then
    echo 'Byparr checkout differs from the reviewed commit' >&2
    exit 1
fi
export UV_CACHE_DIR="$task_root/cache/uv"
export UV_PYTHON_INSTALL_DIR="$task_root/python"
export UV_LINK_MODE=copy
export XDG_CACHE_HOME="$task_root/cache"
"$task_root/tools/bin/uv" sync --frozen --no-dev
git rev-parse HEAD
echo 'Byparr Python environment prepared; browser installation follows separately.'
