#!/bin/sh
# Keepalived health check: succeed only when the local controller API is serving.
curl -sf -m 1 http://127.0.0.1:8080/healthz >/dev/null 2>&1
