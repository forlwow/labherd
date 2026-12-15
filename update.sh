#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
case "${1:-}" in
  web)
    [[ $# -ge 2 && $# -le 3 ]] || { echo '用法: ./update.sh web 用户@主机 [远端仓库目录]' >&2; exit 2; }
    host=$2
    dir=${3:-labherd}
    [[ $host != -* && $dir =~ ^[a-zA-Z0-9_./-]+$ ]] || { echo '请检查主机名和远端路径' >&2; exit 2; }
    client=${LABHERD_SSH:-ssh}
    make web-build
    python3 deploy/update.py web-pack | "$client" -T "$host" "cd '$dir' && ./update.sh web-install"
    ;;
  agent)
    [[ ${2:-} =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] || { echo '用法: ./update.sh agent vX.Y.Z [--limit 主机] [-K]' >&2; exit 2; }
    version=$2
    shift 2
    cd deploy/ansible
    export PATH="$PATH:$HOME/.local/bin"
    exec ansible-playbook agent.yml -e "labherd_version=$version" "$@"
    ;;
  *)
    exec python3 deploy/update.py "$@"
    ;;
esac
