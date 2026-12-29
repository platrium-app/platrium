#!/bin/sh
# Runs after the package was removed, but not after an update.
case "$1" in
  remove | purge | 0) rm -f /etc/apt/sources.list.d/platrium.sources /etc/zypp/repos.d/platrium.repo /etc/yum.repos.d/platrium.repo ;;
esac
