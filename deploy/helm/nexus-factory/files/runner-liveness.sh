#!/bin/sh
# Liveness probe of the Forgejo runner. It asks the Docker API of dind for the container create events of the last
# <windowSeconds> and fails when there is none: a runner that takes jobs creates job containers. It runs under the
# BusyBox sh, wget and date of the runner image, and only uses the flags that GNU wget and date share with them.
# Usage: sh runner-liveness.sh <windowSeconds>. Exit 0: a container was created; 1: none, or no answer; 2: bad usage.

case "$1" in
  '' | *[!0-9]*)
    echo "usage: runner-liveness.sh <windowSeconds>: the window must be a number of seconds"
    exit 2
    ;;
esac
window=$1

if [ -z "$DOCKER_HOST" ]; then
  echo "DOCKER_HOST is empty: the address of the Docker API of dind is unknown"
  exit 1
fi
address="http://${DOCKER_HOST#tcp://}"

until=$(date +%s) || exit 1
since=$((until - window))
since_text=$(date -u -d "@$since" +%Y-%m-%dT%H:%M:%SZ) || exit 1
until_text=$(date -u -d "@$until" +%Y-%m-%dT%H:%M:%SZ) || exit 1

# {"type":["container"],"event":["create"]}, URL-encoded.
filters='%7B%22type%22%3A%5B%22container%22%5D%2C%22event%22%3A%5B%22create%22%5D%7D'

if ! body=$(wget -q -T 10 -O - "$address/events?since=$since&until=$until&filters=$filters" 2>/dev/null); then
  echo "the Docker API of dind at $address did not return its events for $since_text to $until_text"
  exit 1
fi

if [ -z "$body" ]; then
  echo "no container created on dind from $since_text to $until_text (window $window s)"
  exit 1
fi
