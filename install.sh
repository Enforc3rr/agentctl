#!/usr/bin/env bash
# Install agentctl.
#
#   curl -fsSL https://raw.githubusercontent.com/Enforc3rr/agentctl/main/install.sh | bash
#
# Downloads the release binary for this OS and CPU, checks it against the
# release's checksums.txt, and puts it in a bin directory. With no release
# available it builds from source with `go install` if Go is installed.
#
# Settings (environment variables):
#   AGENTCTL_VERSION      release tag to install, e.g. v0.1.0 (default: latest)
#   AGENTCTL_INSTALL_DIR  where to put the binary (default: /usr/local/bin if
#                         writable, else ~/.local/bin)
#   AGENTCTL_FROM_SOURCE  set to 1 to skip release binaries and use go install
#
# Everything runs inside main(), so a download cut off halfway runs nothing.

set -euo pipefail

REPO="Enforc3rr/agentctl"
MODULE="github.com/Enforc3rr/agentctl/cmd/agentctl"

say() { printf 'agentctl install: %s\n' "$*" >&2; }
die() {
	say "error: $*"
	exit 1
}
have() { command -v "$1" >/dev/null 2>&1; }

fetch() { # fetch URL OUTFILE
	if have curl; then
		curl -fsSL --proto '=https' --tlsv1.2 --connect-timeout 15 --max-time 300 --retry 3 -o "$2" "$1"
	elif have wget; then
		wget -q --https-only --timeout=30 --tries=3 -O "$2" "$1"
	else
		die "need curl or wget"
	fi
}

detect_os() {
	case "$(uname -s)" in
	Linux) echo linux ;;
	Darwin) echo darwin ;;
	MINGW* | MSYS* | CYGWIN*) die "on Windows, download the .zip from https://github.com/$REPO/releases or run: go install $MODULE@latest" ;;
	*) die "unsupported OS $(uname -s)" ;;
	esac
}

detect_arch() {
	case "$(uname -m)" in
	x86_64 | amd64) echo amd64 ;;
	arm64 | aarch64) echo arm64 ;;
	*) die "unsupported CPU $(uname -m); try: go install $MODULE@latest" ;;
	esac
}

# Prints the latest release tag, or nothing if the repo has no release yet.
# Reads the redirect of /releases/latest, so no API token or rate limit.
# Fails if GitHub can't be reached, so a network error is never mistaken
# for "no release".
latest_tag() {
	local url=""
	if have curl; then
		url=$(curl -fsSLI --proto '=https' --connect-timeout 15 --max-time 60 -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest" 2>/dev/null) || true
	elif have wget; then
		url=$(wget -q --https-only --timeout=30 --max-redirect=5 -S --spider "https://github.com/$REPO/releases/latest" 2>&1 | awk '/^  Location: /{l=$2} END{print l}') || true
	fi
	url=$(printf '%s' "$url" | tr -d '\r')
	case "$url" in
	*/releases/tag/*) printf '%s\n' "${url##*/}" ;;
	*/releases | */releases/) ;; # no release yet: GitHub redirects to the list
	*) return 1 ;;
	esac
}

sha256_of() {
	if have sha256sum; then
		sha256sum "$1" | awk '{print $1}'
	elif have shasum; then
		shasum -a 256 "$1" | awk '{print $1}'
	else
		die "need sha256sum or shasum to verify the download"
	fi
}

pick_dir() {
	if [ -n "${AGENTCTL_INSTALL_DIR:-}" ]; then
		case "$AGENTCTL_INSTALL_DIR" in
		/*) echo "${AGENTCTL_INSTALL_DIR%/}" ;;
		*) echo "$PWD/${AGENTCTL_INSTALL_DIR%/}" ;; # go install needs an absolute GOBIN
		esac
	elif [ -d /usr/local/bin ] && [ -w /usr/local/bin ]; then
		echo /usr/local/bin
	else
		echo "${HOME:?HOME is not set}/.local/bin"
	fi
}

from_source() { # from_source DIR VERSION
	have go || die "no release binary available and Go is not installed. Install Go 1.27+ (https://go.dev/dl/) and re-run, or wait for a release."
	local ref="${2:-latest}"
	say "building $MODULE@$ref with go install"
	GOBIN="$1" go install "$MODULE@$ref"
}

from_release() { # from_release DIR TAG OS ARCH
	local dir="$1" tag="$2" os="$3" arch="$4"
	local ver="${tag#v}"
	local archive="agentctl_${ver}_${os}_${arch}.tar.gz"
	local base="https://github.com/$REPO/releases/download/$tag"
	local tmp
	tmp=$(mktemp -d 2>/dev/null || mktemp -d -t agentctl) || die "cannot create a temporary directory"
	TMP_INSTALL=$tmp
	trap 'rm -rf "$TMP_INSTALL"' EXIT

	say "downloading agentctl $tag for $os/$arch"
	fetch "$base/$archive" "$tmp/$archive" || die "download failed: $base/$archive"
	fetch "$base/checksums.txt" "$tmp/checksums.txt" || die "download failed: $base/checksums.txt"

	local want got
	want=$(awk -v f="$archive" '$2 == f || $2 == "*" f {print $1}' "$tmp/checksums.txt")
	[ -n "$want" ] || die "$archive is not listed in checksums.txt"
	got=$(sha256_of "$tmp/$archive")
	[ "$want" = "$got" ] || die "checksum mismatch for $archive (want $want, got $got)"

	tar -xzf "$tmp/$archive" -C "$tmp" agentctl || die "agentctl not found in $archive"
	# Copy next to the target, then rename: atomic, and works while an old
	# agentctl is running (writing over a running binary fails).
	local part="$dir/.agentctl.part.$$"
	if ! { cp "$tmp/agentctl" "$part" && chmod 0755 "$part" && mv -f "$part" "$dir/agentctl"; }; then
		rm -f "$part"
		die "could not write $dir/agentctl"
	fi
}

main() {
	local os arch dir tag
	os=$(detect_os)
	arch=$(detect_arch)
	dir=$(pick_dir)
	mkdir -p "$dir" || die "cannot create $dir"
	[ -w "$dir" ] || die "$dir is not writable; set AGENTCTL_INSTALL_DIR to a directory you own"

	tag=""
	if [ -n "${AGENTCTL_VERSION:-}" ]; then
		tag="v${AGENTCTL_VERSION#v}" # accept 0.1.0 as well as v0.1.0
	fi
	if [ "${AGENTCTL_FROM_SOURCE:-}" = 1 ]; then
		from_source "$dir" "${tag:-latest}"
	else
		if [ -z "$tag" ]; then
			tag=$(latest_tag) || die "could not reach github.com to find the latest release; check your network, or set AGENTCTL_VERSION"
		fi
		if [ -n "$tag" ]; then
			from_release "$dir" "$tag" "$os" "$arch"
		else
			say "no release found yet"
			from_source "$dir" latest
		fi
	fi

	say "installed $("$dir/agentctl" version 2>/dev/null || echo agentctl) to $dir/agentctl"
	case ":$PATH:" in
	*":$dir:"*) ;;
	*) say "$dir is not on your PATH; add this to your shell profile: export PATH=\"$dir:\$PATH\"" ;;
	esac
}

main "$@"
