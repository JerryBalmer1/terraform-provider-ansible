#!/bin/sh
# Captures the golden transmit/worker/process streams for one scenario.
#
# Usage (host, from the repo root; one fresh container per scenario):
#   docker build -t tpa-runner-capture internal/runner/testdata/capture
#   docker run --rm -v "$PWD/internal/runner/testdata:/testdata" \
#     tpa-runner-capture sh /testdata/capture/capture.sh basic
#   (same for "secrets")
#
# Inputs:  /testdata/<scenario>/input        (the private data dir, as rendered by datadir.Files)
# Outputs: /testdata/<scenario>/transmit.bin  (ansible-runner transmit stdout)
#          /testdata/<scenario>/worker.bin    (ansible-runner worker stdout)
#          /testdata/<scenario>/processed/    (ansible-runner process artifacts/<ident>/ dir)
#          /testdata/<scenario>/processed-ls.txt (modes and sizes of processed/, lost on Windows checkouts)
#          /testdata/<scenario>/process.stdout (ansible-runner process stdout)
#
# Determinism of transmit.bin: files get fixed modes (dirs 0755, files 0644,
# secret env files 0600) and a fixed mtime (2000-01-01T00:00:00Z, TZ=UTC),
# and sorted_walk.py makes the zip entry order sorted. worker.bin is
# inherently non-deterministic (uuids, timestamps, pids).
set -eu
s=$1
export TZ=UTC
src=/testdata/$s/input
out=/testdata/$s
work=/tmp/cap
pdd=$work/pdd

rm -rf "$work"
mkdir -p "$pdd"
cp -R "$src/." "$pdd/"
find "$pdd" -type d -exec chmod 0755 {} +
find "$pdd" -type f -exec chmod 0644 {} +
for f in env/passwords env/ssh_key env/vault_password; do
  if [ -f "$pdd/$f" ]; then chmod 0600 "$pdd/$f"; fi
done
find "$pdd" -exec touch -h -d '2000-01-01 00:00:00' {} +

cd "$work"
python3 /testdata/capture/sorted_walk.py transmit "$pdd" -p site.yml -i fixed-ident --omit-env-files > "$out/transmit.bin"

rc=0
ansible-runner worker --private-data-dir=/runner < "$out/transmit.bin" > "$out/worker.bin" || rc=$?
echo "worker exit $rc"

mkdir -p "$work/proc"
rc=0
ansible-runner process "$work/proc" -i fixed-ident < "$out/worker.bin" > "$out/process.stdout" || rc=$?
echo "process exit $rc"

rm -rf "$out/processed"
mkdir -p "$out/processed"
cp -R "$work/proc/artifacts/fixed-ident/." "$out/processed/"
(cd "$work/proc/artifacts/fixed-ident" && find . -printf '%M %s %p\n' | sort -k3) > "$out/processed-ls.txt"
