#!/bin/sh
# Starts 150 idle containers, as 15 compose projects of 10. It runs inside
# the sandbox container: see make crowd.
set -e
for p in $(seq 1 15); do
	for s in $(seq 1 10); do
		docker run -d --init --name "p$p-s$s-1" \
			--label "com.docker.compose.project=p$p" --label "com.docker.compose.service=s$s" \
			alpine:3.23 sleep infinity >/dev/null
	done
done
docker ps -q | wc -l
