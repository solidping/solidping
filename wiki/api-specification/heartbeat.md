# Heartbeat

Token-based authentication via the URL identifier. Used for cron job and heartbeat monitoring.

### POST /api/v1/heartbeat/:org/:identifier
Send a heartbeat ping. Auth: public (token in URL)

### GET /api/v1/heartbeat/:org/:identifier
Send a heartbeat ping (GET variant for simple HTTP clients). Auth: public (token in URL)

`404` means that the organization or the check does not exist. While the database is restarting or too slow, the answer is
`503 SERVICE_BUSY` with `Retry-After`: the ping was not recorded, send it again.
