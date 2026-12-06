# 1A 起单进程模块化单体（cmd/server）唯一配置模板。
# 生成方式：deploy/scripts/render-configs.sh 用 envsubst 渲染到
#   ${APP_ROOT}/conf/server/config.yaml
# 单库：data.database.source 的 dbname 固定取 POSTGRES_DB（lib.sh 已保证缺省为 algo）。
server:
  http:
    addr: ${SERVER_HTTP_ADDR}
    timeout: 10s
  jwt_secret: ${JWT_SECRET}
data:
  database:
    driver: postgres
    source: host=${POSTGRES_HOST} user=${POSTGRES_USER} password=${POSTGRES_PASSWORD} dbname=${POSTGRES_DB} port=${POSTGRES_PORT} sslmode=disable TimeZone=Asia/Shanghai
  redis:
    addr: ${REDIS_HOST}:${REDIS_PORT}
    password: ${REDIS_PASSWORD}
    read_timeout: 1s
    write_timeout: 1s
