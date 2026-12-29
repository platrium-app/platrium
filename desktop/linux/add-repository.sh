#!/bin/sh
# Runs after the package was installed, and lets the system find newer versions. Only the first time,
# so that a repository which somebody turned off stays off. dpkg and rpm say in their own way what
# happens: "configure" without an older version, or how many versions there are now.
set -e
case "$1:$2" in
  configure: | 1:) ;;
  *) exit 0 ;;
esac
if grep -qs '^add_repository=false' /etc/default/platrium; then exit 0; fi

url=https://releases.platrium.org/linux
key=/usr/share/platrium/packages.asc
if [ "$1" = configure ]; then
  cat > /etc/apt/sources.list.d/platrium.sources <<END
# Added by the package platrium. "Enabled: no" turns it off.
Types: deb
URIs: $url/deb
Suites: stable
Components: main
Architectures: $(dpkg --print-architecture)
Signed-By: $key
END
  exit 0
fi
for folder in /etc/zypp/repos.d /etc/yum.repos.d; do
  [ -d "$folder" ] || continue
  cat > "$folder/platrium.repo" <<END
# Added by the package platrium. "enabled=0" turns it off.
[platrium]
name=Platrium
baseurl=$url/rpm
enabled=1
autorefresh=1
gpgcheck=1
repo_gpgcheck=1
gpgkey=file://$key
END
  break
done
