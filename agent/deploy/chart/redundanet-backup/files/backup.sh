#!/bin/sh
# One backup. The namespace's objects are read (objects.sh), then they and
# every volume under /backup/volumes go into the bucket, and after that
# restic forgets what KEEP says. run.sh runs it; by hand it is `backup`.
if [ "$RESTORE" = true ]; then echo "backup: this pod is in restore mode and makes none"; exit 1; fi
exec 9>/work/backup.lock
if ! flock -n 9; then echo "backup: another one is running"; exit 0; fi

# The agent writes the key pair when it has an identity and its S3
# interface is on. Until then there is nothing to store to.
n=0
until [ -s "$AWS_SHARED_CREDENTIALS_FILE" ]; do
  # Said after half a minute, which is longer than an agent takes to start,
  # and then every five minutes.
  if [ $((n % 60)) -eq 6 ]; then
    echo "backup: waiting for the agent, which has written no S3 key pair: the device has no identity yet"
  fi
  n=$((n + 1)); sleep 5
done
start=$(date +%s)

# A repository that is there refuses a second init at once, where asking
# for one that is not there would be tried for minutes.
if restic init >/work/tmp/init.out 2>&1; then
  echo "backup: made the repository in the bucket"
elif ! grep -q "already" /work/tmp/init.out; then
  echo "backup: the repository could not be made or opened:"; tail -3 /work/tmp/init.out
  exit 1
fi
# A lock in the repository is restic's own, of a run that was cut off: the
# bucket is this pod's alone, and no other restic runs in it now. restic
# by itself would count such a lock as stale only after half an hour.
# The bucket of a pod on a seat is another device's, which may have lent it
# to more than this pod: there only the locks restic itself counts as stale
# are taken off. That is so for a seat from a Secret and for one an issuer
# signed.
if ! pgrep -f '^/usr/bin/restic' >/dev/null 2>&1; then
  if [ -n "$SEAT_SECRET$ISSUER_SECRET" ]; then restic unlock >/dev/null 2>&1; else restic unlock --remove-all >/dev/null 2>&1; fi
fi

if [ "$OBJECTS" = true ]; then
  /bin/sh /scripts/objects.sh /backup/objects || { echo "backup: the objects could not be read, so no backup is made without them"; exit 1; }
fi

restic backup /backup
rc=$?
# 3: a snapshot was saved, and some files could not be read.
if [ "$rc" -eq 3 ]; then
  echo "backup: stored, but some files could not be read (the lines above name them)"
elif [ "$rc" -ne 0 ]; then
  echo "backup: restic stopped with status $rc"; exit 1
fi

if [ -n "$KEEP" ]; then
  # KEEP is flags, several words.
  # shellcheck disable=SC2086
  restic forget $KEEP --prune >/work/tmp/forget.out 2>&1 || {
    echo "backup: stored, but the older backups could not be forgotten:"; tail -3 /work/tmp/forget.out; exit 1
  }
  grep -E "^(keep|remove) [0-9]+ snapshots" /work/tmp/forget.out
fi
echo "backup: done in $(( $(date +%s) - start )) s"
