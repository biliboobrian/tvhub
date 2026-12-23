#!/bin/sh
# Starts the FlareSolverr shipped in the image, then tvhub.
#
# FlareSolverr only runs when FLARESOLVERR_URL names this container (the
# default): give another address to use a FlareSolverr of your own, or an
# empty one to do without. It listens on the loopback only, under its own
# user, and is started again if it dies.
set -e

LOCAL_SOLVER="http://127.0.0.1:8191"
: "${FLARESOLVERR_URL=$LOCAL_SOLVER}"
export FLARESOLVERR_URL

if [ "${FLARESOLVERR_URL%/}" = "$LOCAL_SOLVER" ]; then
  (
    cd /app
    while :; do
      # PORT is tvhub's: FlareSolverr reads the same name for its own.
      env HOME=/app HOST=127.0.0.1 PORT=8191 LOG_LEVEL="${FLARESOLVERR_LOG_LEVEL:-warning}" \
        setpriv --reuid=flaresolverr --regid=flaresolverr --init-groups \
        /usr/local/bin/python -u /app/flaresolverr.py || true
      echo "flaresolverr: arrêté, relance dans 5 s" >&2
      sleep 5
    done
  ) &
fi

exec /opt/tvhub/tvhub "$@"
