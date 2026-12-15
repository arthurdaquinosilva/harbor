#!/bin/sh
# What sandbox.sh does, in Podman, which has no compose: the labels compose
# would set are written by hand. It runs inside the sandbox container: see
# make sandbox-podman.
set -e
run="podman run --cgroups=enabled --cgroupns=private"
mkdir -p /sandbox/app && cd /sandbox

cat > app/Dockerfile <<'END'
FROM docker.io/library/alpine:3.23
RUN dd if=/dev/urandom of=/base bs=1M count=20
COPY version /version
RUN dd if=/dev/urandom of=/app bs=1M count=10
CMD ["sleep", "infinity"]
END
echo 1 > app/version
podman build -q app # no name: untagged
echo 2 > app/version
podman build -q -t docker.io/sandbox/app:2 app

podman network create --label com.docker.compose.project=shop shop_default
podman volume create --label com.docker.compose.project=shop --label com.docker.compose.volume=data shop_data
service() { # name, what it depends on, then podman run's arguments
	name=$1 deps=$2
	shift 2
	$run -d --init --name "shop-$name-1" --network shop_default --label com.docker.compose.project=shop \
		--label "com.docker.compose.service=$name" --label "com.docker.compose.depends_on=$deps" "$@"
}
service db "" -v shop_data:/data docker.io/sandbox/app:2 sh -c 'dd if=/dev/urandom of=/data/db bs=1M count=15; sleep infinity'
service api db:service_started:false docker.io/sandbox/app:2 sh -c 'dd if=/dev/urandom of=/tmp/scratch bs=1M count=5; sleep infinity'
service web api:service_started:false docker.io/sandbox/app:2

$run -d --init --name loner -v /cache docker.io/library/alpine:3.23 sh -c 'dd if=/dev/urandom of=/cache/x bs=1M count=7; sleep infinity'
$run --name failed -v /left docker.io/library/alpine:3.23 sh -c 'dd if=/dev/urandom of=/left/x bs=1M count=3; exit 3' || true
$run --rm -v uploads:/u docker.io/library/alpine:3.23 dd if=/dev/urandom of=/u/x bs=1M count=9
podman network create unused
sleep 2
podman pause shop-web-1
podman ps -a
