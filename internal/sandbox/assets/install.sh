# Installs packages in a container made from the sandbox image, which then
# becomes the project's image (tools.go). Runs as root there, with a network;
# archive.sh comes before it. The output is that of sandboxmod/install.sh.
# In: PKGS MAX. /cache is the project's own, kept between installs.
export LC_ALL=C DEBIAN_FRONTEND=noninteractive
only_own_archive /tmp/prefs
printf '#!/bin/sh\nexit 101\n' >/usr/sbin/policy-rc.d && chmod 755 /usr/sbin/policy-rc.d # no services start here
log() { grep '^[EW]:' /tmp/log | sed 's/^/@log /' | tail -8; }
programs() { find /usr/bin /usr/sbin /usr/games /usr/local/bin \( -type f -o -type l \) 2>/dev/null | sed 's,.*/,,' | sort -u; }
packages() { dpkg-query -W -f '${Package} ${Version}\n' | sort; }

apt-get $APT update >/tmp/log 2>&1 || { log; exit 4; }
known || { suggest "$miss" /cache; exit 3; }
need=$(apt-get $APT install -y --no-remove --no-install-recommends --print-uris -qq $PKGS 2>/tmp/log | grep "^'" | awk '{s+=$3} END {printf "%d", s}')
if [ "$need" = 0 ]; then
  grep -q '^E:' /tmp/log && { log; exit 4; }
  echo @already; exit 0
fi
echo "@bytes $need"
[ "$need" -gt "$MAX" ] && exit 6
packages >/tmp/p0; programs >/tmp/c0
apt-get $APT install -y --no-remove --no-install-recommends $PKGS >/tmp/log 2>&1 || { log; exit 4; }
for f in /usr/games/*; do [ -e "$f" ] && [ ! -e "/usr/bin/$(basename "$f")" ] && ln -s "$f" /usr/bin/; done
sh -c true && python3 -c 'import ssl' || exit 5
packages >/tmp/p1; programs >/tmp/c1
comm -13 /tmp/p0 /tmp/p1 | sed 's/^/@pkg /'
comm -13 /tmp/c0 /tmp/c1 | sed 's/^/@cmd /'
apt-get clean; rm -rf /var/lib/apt/lists/* /tmp/prefs /tmp/log /tmp/p0 /tmp/p1 /tmp/c0 /tmp/c1
echo @done
