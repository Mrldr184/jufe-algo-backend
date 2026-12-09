[Unit]
Description=Run JUFE Algo health check (healthz + PostgreSQL + disk every 10 minutes)

[Timer]
OnCalendar=${HEALTHCHECK_TIMER_ON_CALENDAR}
RandomizedDelaySec=30s

[Install]
WantedBy=timers.target
