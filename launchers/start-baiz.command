#!/bin/sh
set -eu
BAIZ_LAUNCH_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
cd "$BAIZ_LAUNCH_DIR"
if [ ! -x ./baiz ]; then
  echo '未找到 Baiz 可执行文件，请完整解压发布包。'
  exit 1
fi
exec ./baiz -open "$@"
