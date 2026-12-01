#!/bin/sh
# Installs $AUTHORIZED_KEYS for $SSH_USER, generates host keys, then runs sshd.
set -eu
home=$(getent passwd "$SSH_USER" | cut -d: -f6)
install -d -m 0700 -o "$SSH_USER" -g "$SSH_USER" "$home/.ssh"
printf '%s\n' "${AUTHORIZED_KEYS:-}" > "$home/.ssh/authorized_keys"
chown "$SSH_USER:$SSH_USER" "$home/.ssh/authorized_keys"
chmod 0600 "$home/.ssh/authorized_keys"
ssh-keygen -A
exec /usr/sbin/sshd -D -e
