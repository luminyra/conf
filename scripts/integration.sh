#!/bin/sh
# Run the startup-source tests against an isolated agent.
set -eu
consul=$(docker run -d --rm -p 127.0.0.1::8500 hashicorp/consul:1.21.5@sha256:6126c30072690cb3173a450ff5bde120c3a01e11c9dccab83b1b2314d4c828bd agent -dev -client=0.0.0.0)
trap 'docker stop "$consul" >/dev/null' EXIT
export CONSUL_HTTP_ADDR="http://$(docker port "$consul" 8500/tcp)"
wait_for() {
	for i in $(seq 1 90); do
		if curl -fsS "$1" >/dev/null 2>&1; then return 0; fi
		sleep 1
	done
	echo "Service did not become ready at $1" >&2
	return 1
}
wait_for "$CONSUL_HTTP_ADDR/v1/status/leader"
(cd consul && go test -count=1 -tags=integration -run '^TestConsulIntegration$' .)
