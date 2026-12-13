#!/bin/sh
set -eu
umask 077
cd "$(dirname "$0")/../../.."

if [ "$#" -ne 1 ]; then
    echo "Usage: $0 OUTPUT_DIRECTORY" >&2
    exit 2
fi
mkdir -p "$1"
output=$(cd "$1" && pwd)
scanner=aquasec/trivy:0.72.0@sha256:cffe3f5161a47a6823fbd23d985795b3ed72a4c806da4c4df16266c02accdd6f
docker run --rm -v "$output:/scan" "$scanner" image \
    --cache-dir /scan/cache --download-db-only --no-progress
archive=$(mktemp "$output/.image.XXXXXXXX")
trap 'rm -f "$archive"' EXIT
trap 'exit 1' HUP INT TERM

scanned=' '
for service in $(docker compose config --services); do
    container=$(docker compose ps -aq "$service" | head -n 1)
    if [ -z "$container" ]; then
        echo "Start the full Compose stand before scanning. Missing service $service." >&2
        exit 1
    fi
    image=$(docker inspect -f '{{.Image}}' "$container")
    # LB and OTLP proxy share an image. postgres-access also shares the PostgreSQL image.
    report="$output/${image#sha256:}.json"
    case "$scanned" in
        *" $image "*) ;;
        *)
            docker image save -o "$archive" "$image"
            docker run --rm --network none -v "$output:/scan" "$scanner" image \
                --cache-dir /scan/cache --skip-db-update --skip-java-db-update --offline-scan \
                --scanners vuln --no-progress --format json --output "/scan/$(basename "$report").tmp" \
                --input "/scan/$(basename "$archive")"
            mv "$report.tmp" "$report"
            scanned="$scanned$image "
            ;;
    esac
    printf '%s %s\n' "$service" "$image"
done
