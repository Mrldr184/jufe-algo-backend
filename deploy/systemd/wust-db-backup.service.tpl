[Unit]
Description=JUFE Algo PostgreSQL Backup
After=docker.service

[Service]
Type=oneshot
User=${APP_USER}
WorkingDirectory=${APP_ROOT}/tracker
# backup-db.sh 自己 source deploy/.env；不再重复 EnvironmentFile（避免双份环境源）。
ExecStart=${APP_ROOT}/tracker/deploy/scripts/backup-db.sh
PrivateTmp=true
NoNewPrivileges=true
