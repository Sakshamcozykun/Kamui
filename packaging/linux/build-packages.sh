#!/usr/bin/env bash
# Build Linux .deb and .rpm packages from the release binaries in dist/.
set -euo pipefail

version="${1:?usage: build-packages.sh <version>}"
maintainer="Saksham Gupta <Sakshamcozykun@users.noreply.github.com>"
homepage="https://github.com/Sakshamcozykun/Kamui"

for arch in amd64 arm64; do
  pkgdir="dist/deb-$arch"
  rm -rf "$pkgdir"
  mkdir -p "$pkgdir/DEBIAN" "$pkgdir/usr/bin"
  cp "dist/kamui-linux-$arch" "$pkgdir/usr/bin/kamui"
  chmod 755 "$pkgdir/usr/bin/kamui"
  size="$(du -sk "$pkgdir/usr" | cut -f1)"
  cat > "$pkgdir/DEBIAN/control" <<EOF
Package: kamui
Version: $version
Section: utils
Priority: optional
Architecture: $arch
Maintainer: $maintainer
Installed-Size: $size
Homepage: $homepage
Description: Movies, anime, manga, music and books from your terminal.
 Kamui is a cross-platform command line app for finding and playing movies,
 anime, and music, and for reading manga, ebooks, and books.
EOF
  dpkg-deb --build --root-owner-group "$pkgdir" "dist/kamui-linux-${arch}.deb"
  rm -rf "$pkgdir"
done

if ! command -v rpmbuild >/dev/null 2>&1; then
  sudo apt-get update
  sudo apt-get install -y rpm
fi

for arch in amd64 arm64; do
  rpmarch="x86_64"
  [ "$arch" = arm64 ] && rpmarch="aarch64"
  topdir="$PWD/dist/rpm-$arch"
  rm -rf "$topdir"
  mkdir -p "$topdir/BUILD" "$topdir/RPMS" "$topdir/SOURCES" "$topdir/SPECS" "$topdir/SRPMS"
  cp "dist/kamui-linux-$arch" "$topdir/SOURCES/kamui"
  cat > "$topdir/SPECS/kamui.spec" <<EOF
Name: kamui
Version: $version
Release: 1
Summary: Movies, anime, manga, music and books from your terminal
License: MIT
URL: $homepage
BuildArch: $rpmarch

%description
Kamui is a cross-platform command line app for finding and playing movies,
anime, and music, and for reading manga, ebooks, and books.

%install
install -Dm755 %{_sourcedir}/kamui %{buildroot}%{_bindir}/kamui

%files
%{_bindir}/kamui
EOF
  rpmbuild --target "$rpmarch" --define "_topdir $topdir" -bb "$topdir/SPECS/kamui.spec"
  cp "$topdir/RPMS/$rpmarch/kamui-$version-1.$rpmarch.rpm" "dist/kamui-linux-${arch}.rpm"
  rm -rf "$topdir"
done

ls -lh dist/kamui-linux-*.deb dist/kamui-linux-*.rpm
