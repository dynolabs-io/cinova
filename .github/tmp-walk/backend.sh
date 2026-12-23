#!/bin/bash
# TEMPORARY, for PR #114 only. Runs the real API with temporary databases and
# ten test films on the macOS runner, until the job ends.
# Usage: backend.sh prepare | start
set -euo pipefail
cd "$(dirname "$0")/../../backend"
w=$RUNNER_TEMP/backend
neo=https://dist.neo4j.org/neo4j-community-5.26.0-unix.tar.gz

if [ "$1" = prepare ]; then
  mkdir -p "$w/neo4j"
  curl -sSfL --retry 3 -o "$w/neo4j.tgz" "$neo"
  sum=$(curl -sSfL --retry 3 "$neo.sha256" | cut -d' ' -f1)
  echo "$sum  $w/neo4j.tgz" | shasum -a 256 -c -
  tar xzf "$w/neo4j.tgz" -C "$w/neo4j" --strip-components=1
  go build -o "$w/api" ./cmd/api
  go build -o "$w/seed" ./cmd/tmpseed
  (cd ../.github/tmp-walk/databases && go mod tidy && go build -o "$w/databases" .)
  exit 0
fi

export JAVA_HOME=${JAVA_HOME_17_arm64:-${JAVA_HOME_17_X64:-}}
printf '%s\n' server.default_listen_address=127.0.0.1 server.bolt.enabled=true \
  server.bolt.listen_address=127.0.0.1:7687 server.http.enabled=false server.https.enabled=false \
  server.memory.heap.max_size=512m server.memory.pagecache.size=128m dbms.usage_report.enabled=false \
  > "$w/neo4j/conf/neo4j.conf"
"$w/neo4j/bin/neo4j-admin" dbms set-initial-password testpassword > /dev/null
nohup "$w/neo4j/bin/neo4j" console > "$w/neo4j.log" 2>&1 &
nohup "$w/databases" "$w" 15432 > "$w/databases.log" 2>&1 &
for _ in $(seq 90); do
  grep -q "Started\." "$w/neo4j.log" && grep -q "databases ready" "$w/databases.log" && break
  sleep 1
done
if ! grep -q "databases ready" "$w/databases.log"; then
  echo "the databases did not start"; tail -20 "$w/databases.log" "$w/neo4j.log"; exit 1
fi

export NEO4J_URI=bolt://127.0.0.1:7687 NEO4J_USER=neo4j NEO4J_PASSWORD=testpassword \
  DATABASE_URL="postgres://postgres:postgres@127.0.0.1:15432/postgres?sslmode=disable" \
  REDIS_URL=redis://127.0.0.1:15433 JWT_SECRET=test AXON_URL=http://127.0.0.1:1 PORT=8080
"$w/seed"
nohup "$w/api" > "$w/api.log" 2>&1 &
for _ in $(seq 40); do
  curl -sf -o /dev/null http://localhost:8080/readyz && exit 0
  sleep 0.5
done
echo "the API did not start"; tail -20 "$w/api.log"; exit 1
