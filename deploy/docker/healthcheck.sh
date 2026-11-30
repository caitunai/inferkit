#!/bin/sh
set -eu

# A registered API must reject an unauthenticated POST before inference or usage
# reporting. Missing routes (404), missing processes and server failures fail.
if [ "$#" -eq 0 ]; then
    set -- /api/image/filter
fi
for path do
    status=$(curl --silent --show-error --max-time 3 --output /dev/null \
        --write-out '%{http_code}' --request POST "http://127.0.0.1:${PORT:-8080}${path}") || exit 1
    [ "$status" = 403 ] || exit 1
done
