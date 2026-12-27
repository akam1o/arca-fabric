#!/bin/sh
set -eu
version=${1:?usage: build-debs.sh VERSION [binary-directory]}
bin=${2:-bin}
dpkg --validate-version "$version"
mkdir -p dist
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

for role in controller agent cli cni router-agent; do
    package=arca-fabric-$role
    root=$tmp/$package
    mkdir -p "$root/DEBIAN"
    exe=fabric-$role
    path=usr/bin
    case "$role" in
        cli) exe=fabricctl ;;
        cni)
            path=opt/cni/bin
            install -Dm644 deploy/cni/10-arca-fabric.conf "$root/usr/share/doc/$package/10-arca-fabric.conf.example"
            ;;
        *)
            env=/etc/arca-fabric/$role.env
            install -Dm600 "deploy/debian/$role.env" "$root$env"
            echo "$env" > "$root/DEBIAN/conffiles"
            mkdir -p "$root/usr/lib/systemd/system"
            sed 's|/usr/local/bin/|/usr/bin/|; /^ExecStart=/i ExecStartPre=/usr/bin/test -n ${FABRIC_TOKEN}' \
                "deploy/systemd/$package.service" > "$root/usr/lib/systemd/system/$package.service"
            for script in postinst prerm postrm; do
                install -m755 "deploy/debian/$script" "$root/DEBIAN/$script"
            done
            ;;
    esac
    install -Dm755 "$bin/$exe" "$root/$path/$exe"
    cat > "$root/DEBIAN/control" <<EOF
Package: $package
Version: $version
Architecture: amd64
Maintainer: arca-fabric maintainers <akam1o@users.noreply.github.com>
Section: net
Priority: optional
Homepage: https://github.com/akam1o/arca-fabric
Description: arca-fabric VPC networking - $exe
EOF
    dpkg-deb --root-owner-group -Zgzip --build "$root" dist/
done
(cd dist && sha256sum arca-fabric-*_"${version}"_amd64.deb > SHA256SUMS-deb)
