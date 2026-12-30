#!/bin/sh
# Build the helper unprivileged first. This script installs only the supplied artifact.
set -eu
PATH=/usr/bin:/bin:/usr/sbin:/sbin
export PATH
if [ "$(uname -s)" != Darwin ] || [ "$(id -u)" != 0 ] || [ "$#" -ne 3 ]; then
    echo 'Usage: sudo install-macos.sh BUILT-HELPER PROFILE.json LOCAL-USERNAME' >&2
    exit 2
fi
helper=$1
profile=$2
account=$3
case "$account" in ''|-*|*[!a-zA-Z0-9_.-]*) echo 'Invalid local account' >&2; exit 2;; esac
uid=$(id -u "$account")
if [ "$uid" = 0 ] || [ ! -f "$helper" ] || [ ! -x "$helper" ] || [ ! -f "$profile" ]; then
    echo 'Expected a non-root account, executable helper and profile file.' >&2
    exit 2
fi
target=/Library/PrivilegedHelperTools/org.jumpserver.private-access
config='/Library/Application Support/JumpServer'
sudoers=/private/etc/sudoers.d/jumpserver-private-access
draft=$(mktemp /private/etc/jms-private-access.XXXXXXXX)
trap 'rm -f "$draft"' EXIT
printf '%s ALL=(root) NOPASSWD:NOSETENV: %s serve\n' "$account" "$target" > "$draft"
visudo -cf "$draft"
/usr/bin/install -d -o root -g wheel -m 0755 /Library/PrivilegedHelperTools "$config" /private/etc/sudoers.d
/usr/bin/install -o root -g wheel -m 0755 "$helper" "$target"
/usr/bin/install -o root -g wheel -m 0644 "$profile" "$config/private-access.json"
/usr/bin/install -o root -g wheel -m 0440 "$draft" "$sudoers"
echo 'JumpServer private access helper installed.'
