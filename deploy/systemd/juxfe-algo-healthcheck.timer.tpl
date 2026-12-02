[Unit]
Description=Run JUXFE Algo health check (Redis watermark every 10 minutes)

[Timer]
OnCalendar=${HEALTHCHECK_TIMER_ON_CALENDAR}
RandomizedDelaySec=30s

[Install]
WantedBy=timers.target
