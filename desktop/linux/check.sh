#!/bin/sh
# Installs the package that fits this distribution, as root in a new container, and looks whether
# everything is there: check.sh, with the packages in /packages. What repository.sh made of them is in
# /repository, with the key it was signed with in key.asc.
set -eu

# It has to run without anything installed.
(cd /tmp && tar -xzf /packages/*.tar.gz && ./platrium --version && ./platrium-agent --version)

if command -v apt-get >/dev/null; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -q
  apt-get install -yq --no-install-recommends /packages/*.deb
  source=/etc/apt/sources.list.d/platrium.sources
  update="apt-get update -q -o APT::Update::Error-Mode=any"
  again="apt-get install -yq --no-install-recommends --reinstall platrium"
  remove="apt-get purge -yq platrium"
elif command -v dnf >/dev/null; then
  dnf install -y --setopt=install_weak_deps=False /packages/*.rpm
  source=/etc/yum.repos.d/platrium.repo
  update="dnf makecache -y --repo platrium"
  again="dnf reinstall -y --repo platrium platrium"
  remove="dnf remove -y platrium"
else
  zypper --non-interactive install --allow-unsigned-rpm --no-recommends /packages/*.rpm
  source=/etc/zypp/repos.d/platrium.repo
  update="zypper --non-interactive --gpg-auto-import-keys refresh platrium"
  again="zypper --non-interactive install --force --no-recommends --from platrium platrium"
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

# Newer versions come from the repository, here with another address and key.
grep -q "https://releases.platrium.org/linux/" "$source"
sed -i "s,https://releases.platrium.org/linux/,file:///repository/," "$source"
cp /repository/key.asc /usr/share/platrium/packages.asc
$update
rm /usr/bin/platrium
$again
platrium --version

$remove
if [ -e "$source" ]; then exit 1; fi
if ls /usr/bin/platrium*; then exit 1; fi
