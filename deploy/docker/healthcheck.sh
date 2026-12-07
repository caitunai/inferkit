#!/bin/sh
set -eu

# The image starts with classification only. Compose requires both models.
if [ "$#" -eq 0 ]; then
    set -- filter
fi
query=
for model do
    case "$model" in
        filter|ocr) query="${query}&model=${model}" ;;
        *) printf 'unknown health check model: %s\n' "$model" >&2; exit 1 ;;
    esac
done

status=$(curl --noproxy '*' --silent --show-error --max-time 3 --output /dev/null \
    --write-out '%{http_code}' "http://127.0.0.1:${PORT:-8080}/healthz?${query#&}") || exit 1
if [ "$status" != 204 ]; then
    printf 'inferkit health check returned HTTP %s\n' "$status" >&2
    exit 1
fi
