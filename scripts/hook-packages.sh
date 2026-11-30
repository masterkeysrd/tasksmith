#!/bin/sh
set -eu

job=$1
shift
remaining=$#
while [ "$remaining" -gt 0 ]; do
	file=$1
	shift
	remaining=$((remaining - 1))
	case $file in
		*/*) dir=./${file%/*} ;;
		*) dir=. ;;
	esac
	for arg do
		[ "$arg" != "$dir" ] || continue 2
	done
	set -- "$@" "$dir"
done

case $job in
	vet) exec go vet "$@" ;;
	lint)
		if command -v golangci-lint >/dev/null 2>&1; then
			exec golangci-lint run "$@"
		fi
		printf '%s\n' 'Skipping lint: golangci-lint not installed.' ;;
	*) exit 2 ;;
esac
