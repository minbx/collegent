#!/bin/sh
# Security and CTF tools: the same list for the sandbox image (Debian) and for
# remote computers (Debian/Ubuntu), so an agent finds the same tools wherever
# it works. Run as root. A package missing from a release is reported and
# skipped instead of failing the whole install.
#   ctf-tools.sh apt   -- system packages
#   ctf-tools.sh pip   -- Python libraries (into the python3 on PATH)
#   ctf-tools.sh gem   -- Ruby tools
set -u
export DEBIAN_FRONTEND=noninteractive

APT="build-essential gdb gdb-multiarch binutils xxd file bsdextrautils \
 binwalk foremost sleuthkit testdisk libimage-exiftool-perl steghide pngcheck \
 imagemagick tesseract-ocr zbar-tools qrencode ffmpeg sox \
 tshark tcpdump netcat-openbsd socat nmap \
 strace ltrace patchelf nasm upx-ucl qemu-user radare2 \
 john hashcat 7zip unzip zip xz-utils zstd p7zip-full unar sqlite3 jq \
 ruby ruby-dev python3-pip python3-dev libffi-dev libssl-dev"

PIP="pwntools pycryptodome z3-solver sympy gmpy2 scapy capstone unicorn ropgadget pyelftools \
 volatility3 oletools pillow numpy requests"

case "${1:-}" in
apt)
  echo "wireshark-common wireshark-common/install-setuid boolean false" | debconf-set-selections
  apt-get update
  missing=""
  # one by one, so a name that does not exist on this release only skips itself
  for p in $APT; do
    apt-get install -y --no-install-recommends "$p" >/dev/null 2>&1 || missing="$missing $p"
  done
  rm -rf /var/lib/apt/lists/*
  echo "apt: not available here:${missing:- none}"
  ;;
pip)
  flags="--no-cache-dir"
  # Debian/Ubuntu's own python3 refuses system-wide pip installs unless told
  python3 -m pip install --help 2>/dev/null | grep -q break-system-packages && [ -f /usr/lib/python3*/EXTERNALLY-MANAGED ] && flags="$flags --break-system-packages"
  missing=""
  for p in $PIP; do
    python3 -m pip install $flags ${PIP_INDEX_URL:+--index-url $PIP_INDEX_URL} "$p" >/dev/null 2>&1 || missing="$missing $p"
  done
  echo "pip: failed:${missing:- none}"
  ;;
gem)
  gem install --no-document zsteg >/dev/null 2>&1 && echo "gem: zsteg ok" || echo "gem: zsteg failed"
  ;;
*)
  echo "usage: $0 apt|pip|gem" >&2
  exit 2
  ;;
esac
