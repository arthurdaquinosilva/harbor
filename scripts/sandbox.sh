#!/bin/sh
# Fills an empty engine with one of everything harbor can remove: a compose
# project with a paused container, a container with an anonymous volume, a
# failed run, an untagged image, an unused volume and network, build cache.
# It runs inside the sandbox container: see make sandbox.
set -e
mkdir -p /sandbox/app && cd /sandbox

cat > app/Dockerfile <<'END'
FROM alpine:3.23
RUN dd if=/dev/urandom of=/base bs=1M count=20
COPY version /version
RUN dd if=/dev/urandom of=/app bs=1M count=10
CMD ["sleep", "infinity"]
END
echo 1 > app/version
docker build -q app # no name: untagged
echo 2 > app/version
docker build -q -t sandbox/app:latest app
docker tag sandbox/app:latest sandbox/app:2
docker rmi sandbox/app:latest

cat > compose.yaml <<'END'
name: shop
services:
  db:
    image: sandbox/app:2
    init: true
    command: sh -c 'dd if=/dev/urandom of=/data/db bs=1M count=15; sleep infinity'
    volumes: [data:/data]
  api:
    image: sandbox/app:2
    init: true
    command: sh -c 'dd if=/dev/urandom of=/tmp/scratch bs=1M count=5; sleep infinity'
    depends_on: [db]
  web:
    image: sandbox/app:2
    init: true
    depends_on: [api]
volumes:
  data:
END
docker compose up -d
docker run -d --init --name loner -v /cache alpine:3.23 sh -c 'dd if=/dev/urandom of=/cache/x bs=1M count=7; sleep infinity'
docker run --name failed -v /left alpine:3.23 sh -c 'dd if=/dev/urandom of=/left/x bs=1M count=3; exit 3' || true
docker run --rm -v uploads:/u alpine:3.23 dd if=/dev/urandom of=/u/x bs=1M count=9
docker network create unused
sleep 2
docker compose pause web
docker ps -a
