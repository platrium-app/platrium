#!/bin/sh
# Installs the package that fits this distribution, as root in a new container, and looks whether
# everything is there: check.sh, with the packages in /packages.
set -eu

# It has to run without anything installed.
(cd /tmp && tar -xzf /packages/*.tar.gz && ./platrium --version && ./platrium-agent --version)

if command -v apt-get >/dev/null; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -q
  apt-get install -yq --no-install-recommends /packages/*.deb
  remove="apt-get purge -yq platrium"
elif command -v dnf >/dev/null; then
  dnf install -y --setopt=install_weak_deps=False /packages/*.rpm
  remove="dnf remove -y platrium"
else
  zypper --non-interactive install --allow-unsigned-rpm --no-recommends /packages/*.rpm
  remove="zypper --non-interactive remove platrium"
fi

platrium --version
platrium-agent --version
command -v fusermount3
if ldd "$(command -v platrium-desktop)" | grep "not found"; then exit 1; fi
# Nobody is signed in here, so it ends right away, without a screen.
platrium-desktop --login
test -f /etc/xdg/autostart/platrium.desktop
ls /usr/share/applications/*latrium* /usr/share/icons/hicolor/*/apps/platrium-desktop.png

$remove
if ls /usr/bin/platrium*; then exit 1; fi
