#!/bin/sh
# 首次初始化空卷时由官方 Postgres 镜像执行。Controller 不使用数据库超级用户。
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" <<'SQL'
\getenv password LABHERD_DB_PASSWORD
CREATE ROLE workspace LOGIN PASSWORD :'password';
CREATE SCHEMA workspace AUTHORIZATION workspace;
ALTER ROLE workspace IN DATABASE labherd SET search_path = workspace;
SQL
