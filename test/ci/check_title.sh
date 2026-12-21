#!/usr/bin/env bash
set -euo pipefail

# 命令行传实际 PR 标题。提交前可先用当前提交的标题验证。
title=${1-}
pattern='^(feat|fix|refactor|perf|test|docs|build|ci|chore)(\((agent|controller|web|api|db|deploy|ci|docs)\))?: [a-z].*$'
if [[ ! $title =~ $pattern || $title == *. || $title == *[[:space:]] || $title == *[[:cntrl:]]* ]]; then
    echo '标题格式错误，参见 convention.md 第 7.4 节' >&2
    exit 1
fi
