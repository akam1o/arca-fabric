#!/bin/sh
# Run only inside a fresh Debian 13 container.
set -eu
cd dist
sha256sum -c SHA256SUMS-deb
if [ "$(dpkg --print-architecture)" != amd64 ]; then
    dpkg --add-architecture amd64
fi
DEBIAN_FRONTEND=noninteractive apt-get install -y ./*.deb
id arca-fabric
test -x /usr/bin/fabricctl
test -x /opt/cni/bin/fabric-cni
for role in controller agent router-agent; do
    test -x "/usr/bin/fabric-$role"
    test -f "/usr/lib/systemd/system/arca-fabric-$role.service"
    test ! -e "/etc/systemd/system/multi-user.target.wants/arca-fabric-$role.service"
    test "$(stat -c %a /etc/arca-fabric/$role.env)" = 600
done
if [ "$(dpkg --print-architecture)" = amd64 ]; then
    fabric-controller -help
fi
env=/etc/arca-fabric/controller.env
echo '# retained' >> "$env"
dpkg -i ./*.deb
grep -q retained "$env"
packages=$(dpkg-query -W -f='${binary:Package}\n' 'arca-fabric-*')
dpkg --remove $packages
test -f "$env"
dpkg --purge arca-fabric-controller:amd64 arca-fabric-agent:amd64 arca-fabric-router-agent:amd64
test ! -e "$env"
