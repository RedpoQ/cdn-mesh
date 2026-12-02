#!/bin/sh
# The single entry point for the publication verification: the model check first,
# then the same properties against the real code.
#
# Requires: java 11+ (Temurin 21 is what CI uses), curl, go, a POSIX shell.
set -eu

here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo=$(CDPATH= cd -- "${here}/.." && pwd)

# Each half needs its own toolchain in this shell. Say which one is missing
# instead of failing on a bare "command not found" halfway through.
command -v java >/dev/null 2>&1 || {
	echo "java is required for the model check: install a JRE 11 or newer" >&2
	exit 1
}
command -v go >/dev/null 2>&1 || {
	echo "go is required for the code half: put it on PATH in this shell" >&2
	exit 1
}

sh "${here}/publication/run.sh"

cd "${repo}"
go test ./verify/ ./internal/controller/ -count=1 -run \
	'TestVerificationTargetsStillExist|TestPendingIsClearedAfterPublication|TestPublishFailureKeepsTheObligation|TestRollbackNeverRewindsThePublishedVersion|TestPublicationProtocolInvariants'

echo "publication verification: model and code agree"