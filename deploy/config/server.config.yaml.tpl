# 1A 起单进程模块化单体（cmd/server）唯一配置模板。
# 生成方式：deploy/scripts/render-configs.sh 用 envsubst 渲染到
#   ${APP_ROOT}/conf/server/config.yaml
# 单库：data.database.source 的 dbname 固定取 POSTGRES_DB（lib.sh 已保证缺省为 algo）。
# agent/smtp 为可选项：ENABLE_AGENT=0 时进程不构造 agent 模块，空值不参与任何逻辑。
server:
  http:
    addr: ${SERVER_HTTP_ADDR}
    timeout: 10s
  amqp_dsn: amqp://${RABBITMQ_USER}:${RABBITMQ_PASSWORD}@${RABBITMQ_HOST}:${RABBITMQ_PORT}/${RABBITMQ_VHOST}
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
agent:
  model: ${AI_MODEL}
  secret: ${AI_API_KEY}
smtp:
  host: ${SMTP_HOST}
  port: ${SMTP_PORT}
  username: ${SMTP_USERNAME}
  password: ${SMTP_PASSWORD}
  from: ${SMTP_FROM}
