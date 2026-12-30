#!/bin/bash -p
set -eu
script=${BASH_SOURCE[0]}
[[ $script == */* ]] || script=./$script
exec /bin/bash -p "${script%/*}/suixing.sh" status "$@"
