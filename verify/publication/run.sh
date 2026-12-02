#!/bin/sh
# Check the publication protocol model. One command, no arguments.
#
#   1. runs the shipped model and requires every invariant to hold
#   2. runs two deliberately broken variants and requires each to be caught
#
# The second half is the part that keeps this honest: a checker that has never
# reported a violation proves nothing, so CI fails if a variant stops failing.
#
# Requires: java 11+ (Temurin 21 is what CI uses), curl, and a POSIX shell.
set -eu

TLA_VERSION=v1.7.4
TLA_SHA256=936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88
TLA_URL="https://github.com/tlaplus/tlaplus/releases/download/${TLA_VERSION}/tla2tools.jar"

here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
cache="${TLA_CACHE:-${here}/.tools}"
jar="${cache}/tla2tools-${TLA_VERSION}.jar"
work="${TLA_WORK:-${here}/.work}"

if [ ! -f "${jar}" ]; then
	mkdir -p "${cache}"
	tmp="${jar}.part"
	echo "downloading tla2tools ${TLA_VERSION}"
	curl -fsSL "${TLA_URL}" -o "${tmp}"
	if command -v sha256sum >/dev/null 2>&1; then
		echo "${TLA_SHA256}  ${tmp}" | sha256sum -c - >/dev/null
	else
		echo "${TLA_SHA256}  ${tmp}" | shasum -a 256 -c - >/dev/null
	fi
	mv "${tmp}" "${jar}"
fi

command -v java >/dev/null 2>&1 || {
	echo "java is required: install a JRE 11 or newer" >&2
	exit 1
}

cleanup() { rm -rf "${work}"; }
trap cleanup EXIT
mkdir -p "${work}"

tlc() {
	java -cp "${jar}" tlc2.TLC -nowarning -cleanup \
		-metadir "${work}/states-$1" -config "${here}/$1" \
		"${here}/PublicationProtocol.tla" 2>&1
}

fail() {
	echo "FAIL: $1" >&2
	if [ -n "${2:-}" ]; then printf '%s\n' "$2" | tail -n 25 >&2; fi
	exit 1
}

expect_pass() {
	if ! out=$(tlc "$1"); then
		fail "$1 should pass but the checker reported a violation" "${out}"
	fi
	printf '%s\n' "${out}" | grep -q "No error has been found" ||
		fail "$1 produced no verdict" "${out}"
	echo "ok   $1: every invariant holds"
}

expect_violation() {
	# $1 config, $2 the message the violation must carry
	if out=$(tlc "$1"); then
		fail "$1 is expected to be broken, but the checker found no violation"
	fi
	printf '%s\n' "${out}" | grep -q "$2" ||
		fail "$1 was violated, but not as $2" "${out}"
	echo "ok   $1: $2"
}

expect_pass real.cfg
expect_violation clear-before-publish.cfg "Invariant NoSilentDivergence is violated"
expect_violation rollback-reuses-source.cfg "Action property VersionNeverDecreases is violated"
expect_violation resume-clears-pending.cfg "Invariant NoSilentDivergence is violated"

echo "publication protocol: verified"
