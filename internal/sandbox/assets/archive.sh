# What installing tools shares on a host (sandboxmod/install.sh) and for the
# containers' image (install.sh here): only the distribution's own archive is
# used, and a command's name leads to its package. $APT are apt's options.

# only_own_archive FILE: apt preferences that leave out every other archive
# the system may have for itself. (In subshells: os-release sets ID and more.)
only_own_archive() {
  VERSION_CODENAME=$(. /etc/os-release; echo "$VERSION_CODENAME")
  vendor=$(. /etc/os-release; echo "$ID" | awk '{print toupper(substr($0,1,1)) substr($0,2)}') # Kali, for one
  {
    printf 'Package: *\nPin: release n=%s-backports\nPin-Priority: 100\n\n' "$VERSION_CODENAME"
    for o in Debian Ubuntu "$vendor"; do printf 'Package: *\nPin: release o=%s\nPin-Priority: 500\n\n' "$o"; done
    printf 'Package: *\nPin: release o=*\nPin-Priority: -1\n\nPackage: *\nPin: origin *\nPin-Priority: -1\n'
  } >"$1"
  APT="$APT -o Dir::Etc::preferences=$1 -o Dir::Etc::preferencesparts=/dev/null"
}

fetch() {
  if command -v curl >/dev/null; then curl -fsSL -m 90 "$1" 2>/dev/null
  else python3 -c 'import sys, urllib.request as u; sys.stdout.buffer.write(u.urlopen(sys.argv[1], timeout=90).read())' "$1" 2>/dev/null; fi
}

# owners COMMAND DIR: the packages with a program of that name, from the
# archive's list of files (kept in DIR, fetched at most once a week).
owners() {
  c=$2/contents.gz
  if [ -z "$(find "$c" -mtime -7 2>/dev/null)" ]; then
    mkdir -p "$2"
    apt-get $APT indextargets --format '$(SITE) $(RELEASE) $(COMPONENT)' "Created-By: Packages" 2>/dev/null | grep " $VERSION_CODENAME main$" | sort -u | head -1 >"$c.from"
    read -r site rel _ <"$c.from"
    case "$site" in mirror+file:*) site=$(grep -m1 -o 'https\{0,1\}://[^ ]*' "${site#mirror+file:}") ;; esac
    for a in "$(dpkg --print-architecture)" all; do
      fetch "${site%/}/dists/$rel/main/Contents-$a.gz" || fetch "${site%/}/dists/$rel/Contents-$a.gz" || true # Debian's place, Ubuntu's
    done >"$c.new"
    [ -s "$c.new" ] && mv "$c.new" "$c"
  fi
  zcat "$c" 2>/dev/null | grep -E "^usr/(s?bin|games)/$1[[:space:]]" | sed 's/.*[[:space:]]//' | tr ',' '\n' | sed 's,.*/,,' | sort -u | head -5
}

# missing PKGS: says which have no candidate, and what comes close.
suggest() {
  for p in $1; do
    q=$(echo "$p" | sed 's/[+.]/\\&/g')
    echo "@missing $p $( { owners "$q" "$2"; apt-cache $APT search --names-only "$q" 2>/dev/null | cut -d' ' -f1 | head -8; } | awk '!s[$0]++' | tr '\n' ' ')"
  done
}
known() { miss=; for p in $PKGS; do apt-cache $APT policy "$p" 2>/dev/null | grep -q 'Candidate: [^(]' || miss="$miss $p"; done; [ -z "$miss" ]; }
