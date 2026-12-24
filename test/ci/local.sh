#!/usr/bin/env bash
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT

echo '检查标题、Go 依赖和格式'
bash test/ci/check_title.sh "${PR_TITLE-$(git log -1 --format=%s)}"
go mod tidy -diff
golangci-lint fmt --diff > "$scratch/format.diff" || { cat "$scratch/format.diff"; exit 1; }
if [[ -s "$scratch/format.diff" ]]; then
    cat "$scratch/format.diff"
    exit 1
fi
make lint

echo '检查接口兼容性和生成文件'
base=${LABHERD_CI_BASE:-origin/main}
mkdir "$scratch/base"
git archive "$base" buf.yaml api/proto | tar -x -C "$scratch/base"
buf format --diff --exit-code
buf lint
buf breaking --against "$scratch/base"
buf generate -o "$scratch"
diff -ru gen "$scratch/gen"

echo '运行 Go 测试、竞争检测和脚本测试'
go test -count=1 -race -coverprofile=coverage.out ./...
go tool cover -func=coverage.out | tail -n 1
for suite in update diagnose_time cli_probe transfer_engine; do
    python3 -B -Werror "test/integration/${suite}_test.py"
done

echo '检查前端、静态构建和运行时故障恢复'
CGO_ENABLED=0 make release
make web-lint web-test
version=$(git describe --tags --always --dirty)
verify_version() {
    local expected="$1" actual
    shift
    actual=$("$@")
    echo "$actual"
    [[ $actual == "$expected" ]] || { echo "预期版本 $expected" >&2; exit 1; }
}
verify_version "labherd $version" ./bin/labherd --version
verify_version "labherd-agent $version" ./bin/labherd-agent -version
verify_version "labherd-controller: $version" ./bin/labherd-controller -version
python3 -B -Werror test/integration/disk_full_test.py
python3 -B -Werror test/integration/storage_full_test.py
python3 -B -Werror test/integration/workspace_test.py
echo "本地 CI 通过 $version"
