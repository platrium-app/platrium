#!/usr/bin/env bash
# Makes what https://releases.platrium.org/linux has: repository.sh PACKAGES OUT
# Signs with the only secret key that GnuPG has. Needs apt-utils, createrepo-c and rpm.
set -euo pipefail
packages=$(realpath "$1")
mkdir -p "$2"
cd "$2"

key=$(gpg --batch --list-secret-keys --with-colons | awk -F: '$1 == "fpr" { print $10; exit }')

# The systems only have to know the newest version. Older packages stay where they are.
mkdir -p rpm deb/pool latest
cp "$packages"/*.rpm rpm
rpmsign --define "_gpg_name $key" --define "_gpg_digest_algo sha256" --addsign rpm/*.rpm >/dev/null
createrepo_c --quiet rpm
gpg --batch --yes --armor --local-user "$key" --detach-sign rpm/repodata/repomd.xml

cp "$packages"/*.deb deb/pool
(
  cd deb
  for arch in amd64 arm64; do
    mkdir -p "dists/stable/main/binary-$arch"
    apt-ftparchive --arch "$arch" packages pool > "dists/stable/main/binary-$arch/Packages"
  done
  apt-ftparchive -o APT::FTPArchive::Release::Origin=Platrium -o APT::FTPArchive::Release::Label=Platrium \
    -o APT::FTPArchive::Release::Suite=stable -o APT::FTPArchive::Release::Codename=stable \
    -o APT::FTPArchive::Release::Components=main -o APT::FTPArchive::Release::Architectures="amd64 arm64" \
    release dists/stable > Release.new
  mv Release.new dists/stable/Release
  gpg --batch --yes --local-user "$key" --clearsign -o dists/stable/InRelease dists/stable/Release
)

# Addresses for links that never change.
for file in deb/pool/*.deb rpm/*.rpm "$packages"/*.tar.gz; do
  case "$file" in *arm64* | *aarch64*) arch=aarch64 ;; *) arch=x86_64 ;; esac
  case "$file" in *.tar.gz) type=tar.gz ;; *) type=${file##*.} ;; esac
  cp "$file" "latest/platrium-$arch.$type"
done
