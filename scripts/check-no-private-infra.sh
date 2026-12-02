#!/bin/sh
# Refuse to publish the maintainer's own infrastructure.
#
# This repository is developed in public, so everything committed is visible
# forever: a hostname, a server address or a provider name in a fixture is as
# exposed as one in the README. The patterns below are identifiers that have no
# reason to appear here, and the check runs in CI so a careless commit fails
# before anyone reads it.
#
# Placeholder hosts (sub.example.com) and Cloudflare anycast addresses used as
# fixtures are fine: they identify Cloudflare, not a deployment.
set -eu

# Extended regex, case-insensitive. Add a pattern when a new deployment detail
# must never appear; do not add anything an ordinary fixture would contain.
patterns='redpoq\.(de5\.net|[a-z0-9-]+\.)'
patterns="$patterns"'|23\.226\.132\.|198\.84\.84\.'
patterns="$patterns"'|racknerd'
patterns="$patterns"'|BEGIN (RSA|OPENSSH|EC|DSA) PRIVATE KEY'

if hits=$(git grep -I -n -i -E "$patterns" -- . ':(exclude)scripts/check-no-private-infra.sh'); then
	echo "$hits" >&2
	echo "" >&2
	echo "Replace the identifier with a placeholder (sub.example.com, 192.0.2.x) and try again." >&2
	exit 1
fi

echo "no private infrastructure identifiers in tracked files"
