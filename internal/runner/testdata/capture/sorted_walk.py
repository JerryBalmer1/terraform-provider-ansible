"""Run the ansible-runner CLI with a deterministic os.walk.

ansible_runner.utils.streaming.stream_dir zips the private data dir in
os.walk order, which is the filesystem's readdir order (hash order on
overlayfs/ext4, i.e. not reproducible). This wrapper sorts the directory
and file lists in place so the zip entry order is: for each directory
(top-down, sorted), its files sorted, then its subdirectories sorted. That
is the order the Go encoder produces. Nothing else about transmit changes.

Usage: python3 sorted_walk.py transmit <pdd> -p site.yml -i ident ...
"""
import os
import sys

_walk = os.walk


def _sorted_walk(top, topdown=True, onerror=None, followlinks=False):
    for dirpath, dirs, files in _walk(top, topdown, onerror, followlinks):
        dirs.sort()
        files.sort()
        yield dirpath, dirs, files


os.walk = _sorted_walk

from ansible_runner.__main__ import main  # noqa: E402

sys.exit(main())
