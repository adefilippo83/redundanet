#!/bin/sh
# What the restic container runs: a backup when the pod starts, and then
# one EVERY after the last one ended. One that failed is tried again after
# RETRY. With RESTORE=true no backup is made: the container waits, with
# the volumes mounted writable, for a restore by hand.
mkdir -p /work/tmp /work/cache
job=
# restic by the file it is run from: this image's pgrep reads the command
# line, which /scripts/restic starts with that path.
running='^/usr/bin/restic'
stop() {
  [ -n "$job" ] && kill "$job" 2>/dev/null
  # restic takes its lock off the repository when it is told to stop, and
  # the agent, a sidecar, is there until this container is gone.
  pkill -TERM -f "$running" 2>/dev/null
  while pgrep -f "$running" >/dev/null 2>&1; do sleep 1; done
  exit 0
}
trap stop TERM INT
pause() { sleep "$1" & job=$!; wait "$job"; job=; }

if [ "$RESTORE" = true ]; then
  echo "restore: no backup is made, and the volumes are mounted writable"
  while :; do pause 1d; done
fi
while :; do
  /bin/sh /scripts/backup.sh & job=$!
  if wait "$job"; then
    job=; pause "$EVERY"
  else
    job=; echo "backup: failed, and is tried again in $RETRY"; pause "$RETRY"
  fi
done
