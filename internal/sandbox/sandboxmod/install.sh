# Installs Debian packages for a project without root, or takes some away
# again. Runs on the host in the project's tools directory (/workspace here):
#   installs/<id>/*.deb   what each install brought
#   gens/<id>/{usr,etc,opt}   everything unpacked together; current -> one of them
# Commands see current/ laid over the system directories (remote.ExecIn). A
# change makes a new directory beside the old one and then moves the link, so
# programs that are running keep the files they started with.
# archive.sh comes before it (sandbox.ArchiveScript).
# In: ACT (add|remove) ID PKGS MAX. Out: lines starting with @, for install.go.
export LC_ALL=C DEBIAN_FRONTEND=noninteractive
cd /workspace && mkdir -p installs gens probe || exit 1
# Only where the system has apt, and lets an ordinary account lay a directory
# over /usr in a view of its own (Linux 5.11; Ubuntu 24.04 forbids it unless
# the administrator allows user namespaces).
command -v apt-get >/dev/null && command -v dpkg-deb >/dev/null || { echo "@system $(. /etc/os-release; echo "$PRETTY_NAME")"; exit 98; }
unshare -rm mount -t overlay overlay -o lowerdir=/workspace/probe:/usr /usr >/dev/null 2>&1 || exit 97
D=/workspace/installs/$ID
NEW=/workspace/gens/$ID
APT="-o Dir::Cache::archives=$D -o Debug::NoLocking=1 -o Dir::Cache::pkgcache= -o Dir::Cache::srcpkgcache="
only_own_archive /workspace/prefs
# The host's package lists, or fresher ones of our own.
own="-o Dir::State::lists=/workspace/lists"
[ -n "$(find lists/partial -maxdepth 0 -mmin -1440 2>/dev/null)" ] && APT="$APT $own"
fail() { rm -rf "$D" "$NEW" "$NEW.tmp"; exit "$1"; }

# unpack DEB...: into $NEW, as the merged /usr of this system has them.
unpack() {
  T=$NEW.tmp
  for deb in "$@"; do
    rm -rf "$T" && mkdir -p "$T/usr" && dpkg-deb -x "$deb" "$T" || return 1
    for x in bin sbin lib lib32 lib64; do
      if [ -d "$T/$x" ] && [ ! -L "$T/$x" ]; then mkdir -p "$T/usr/$x" && cp -a "$T/$x/." "$T/usr/$x/" && rm -rf "$T/$x"; fi
    done
    # Its install script does not run; the names it would register do.
    dpkg-deb --ctrl-tarfile "$deb" | tar -xO ./postinst 2>/dev/null | tr '\n' ' ' | sed 's/\\ / /g' | grep -o -- '--install  *[^ ]*  *[^ ]*  *[^ ]*' |
      while read -r _ link _ target; do
        case "$link$target" in *[\$\"\'\`]*) continue ;; esac
        [ -e "$T$target" ] && [ ! -e "$T$link" ] && mkdir -p "$T$(dirname "$link")" && ln -s "$target" "$T$link"
      done
    # Not in everyone's PATH: games and sbin.
    for f in "$T"/usr/games/* "$T"/usr/sbin/*; do
      [ -e "$f" ] || continue
      n=$(basename "$f"); [ -e "$T/usr/bin/$n" ] || [ -e "/usr/bin/$n" ] || { mkdir -p "$T/usr/bin" && ln -s "../$(basename "$(dirname "$f")")/$n" "$T/usr/bin/$n"; }
    done
    for d in usr etc opt; do
      [ -d "$T/$d" ] && mkdir -p "$NEW/$d" && { cp -al --remove-destination "$T/$d/." "$NEW/$d/" || return 1; }
    done
    [ "$ACT" = add ] && (cd "$T" && find usr/bin usr/sbin usr/games \( -type f -o -type l \) 2>/dev/null) | sed 's,.*/,@cmd ,'
  done
  rm -rf "$T"
}

# works: the system still does with $NEW over it. (/etc cannot always be
# covered, where something is mounted inside it; the programs are in /usr.)
works() {
  unshare -rm sh -c 'for d in usr etc opt; do [ -d "$1/$d" ] && [ -d "/$d" ] && { mount -t overlay overlay -o "lowerdir=$1/$d:/$d" "/$d" || [ $d != usr ] || exit 1; }; done
    ls / >/dev/null && cat /etc/passwd >/dev/null && sh -c true && { [ ! -x /usr/bin/bash ] || bash -c true; } && { [ ! -x /usr/bin/python3 ] || python3 -c "import ssl"; }' x "$NEW" >/dev/null 2>&1
}

# use $NEW from the next command on; the last few stay for what still runs.
switch() {
  ln -sfn "gens/$ID" current.new && [ -d current.new/ ] && mv -T current.new current || return 1
  ls -1t gens | tail -n +4 | while read -r g; do rm -rf "gens/$g"; done
}

if [ "$ACT" = remove ]; then
  rm -rf "/workspace/installs/$PKGS"
  set -- installs/*/*.deb
  if [ ! -e "$1" ]; then rm -f current; echo @done; exit 0; fi
  mkdir -p "$NEW"; unpack "$@" && works && switch || fail 5
  echo @done; exit 0
fi

# What the project has already is not fetched again.
want=
for p in $PKGS; do ls installs/*/"$p"_*.deb >/dev/null 2>&1 || want="$want $p"; done
PKGS=${want# }
[ -z "$PKGS" ] && { echo @already; exit 0; }

mkdir -p "$D/partial"
fresh() { case "$APT" in *Dir::State::lists*) return 1 ;; esac; mkdir -p lists/partial && apt-get $APT $own update >"$D/log" 2>&1 && touch lists/partial && APT="$APT $own"; }
if ! known; then fresh; known; fi
if [ -n "$miss" ]; then
  suggest "$miss" /workspace/lists
  fail 3
fi
plan() { apt-get $APT install -y --no-remove --no-install-recommends --print-uris -qq $PKGS 2>"$D/log" | grep "^'"; }
need=$(plan | awk '{s+=$3} END {printf "%d", s}')
if [ "$need" = 0 ]; then
  grep -q '^E:' "$D/log" && { sed 's/^/@log /' "$D/log" | tail -8; fail 4; }
  echo @already; fail 0
fi
echo "@bytes $need"
[ "$need" -gt "$MAX" ] && fail 6
get() { apt-get $APT install -y --no-remove --no-install-recommends --download-only $PKGS >"$D/log" 2>&1; }
get || { fresh && get; } || { grep '^[EW]:' "$D/log" | sed 's/^/@log /' | tail -8; fail 4; }
rm -rf "$D/partial" "$D/log"
[ -L current ] && cp -al "$(readlink -f current)" "$NEW"
mkdir -p "$NEW"
unpack "$D"/*.deb || fail 5
works || fail 5
switch || fail 5
for deb in "$D"/*.deb; do echo "@pkg $(dpkg-deb -f "$deb" Package) $(dpkg-deb -f "$deb" Version)"; done
echo @done
