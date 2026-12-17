#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Diphy Labs setup: a wizard in the terminal that sets up a station from start to
# finish (PRODUCT.md, Installer). It needs Docker and nothing else: it writes its
# answers to the .env next to docker-compose.yml, builds the images, starts the
# services and checks that they answer. Run again, it offers the answers already
# given as defaults.
#
#   ./setup.sh
#   ./setup.sh --mode linux --location JO22hh --yes
#
# It runs on the bash of macOS (3.2), so no associative arrays and no mapfile here.

PROJECT=labs
GHCR_IMAGES=ghcr.io/diphylabs/diphy/ # what CI publishes (DIPHY_IMAGES in docker-compose.yml)
LOCAL_IMAGES=diphy-                  # what a build here makes
SOAPY_PORT=55132
THIS_COMPUTER="This computer=host.docker.internal:$SOAPY_PORT"
SIMULATOR="Simulator=radios-sim:$SOAPY_PORT"
DEFAULT_LAT=52.3105 # the simulator's reference point when none is given
DEFAULT_LON=4.7683

# The tools the wizard can start. The ID is both the compose service and the
# tool's ID in Labs. Flags: hackrf (an RTL-SDR does not reach 2.4 GHz), off (not
# ticked unless chosen).
TOOL_IDS=(observatory aircraft vessels sensors receiver drones satellites science wildlife exposure aircraft-feeds vessel-feeds assistant)
TOOL_NAMES=(Observatory Aircraft Vessels Sensors Receiver Drones Satellites Science Wildlife Exposure "Aircraft trackers" "Vessel trackers" Assistant)
TOOL_NEEDS=("" "" "" "" "" aircraft "" "" "" observatory aircraft vessels "")
TOOL_FLAGS=("" "" "" "" "" "hackrf off" "" off off off off off "")
TOOL_NOTES=("" "" "" "" "" "" "keeps up to 50 GB of pictures and recordings" "" "" "" "" "" "")

usage() {
	cat <<'EOF'
Usage: ./setup.sh [options]

Sets up this Diphy Labs station, or changes its answers. Every question has a flag:

  --dir DIR            the Labs folder, with docker-compose.yml (default: here)
  --mode MODE          how this station runs: linux, macos or sim
  --location LOC       the antenna: "lat,lon" or a grid square such as JO22hh
  --password P         the database password (default: keep it, or make one)
  --user NAME          who signs in to Labs (default: keep it, or "operator")
  --user-password P    their password (default: keep it, or ask; with --yes, make one)
  --port PORT          the web port (default 8080)
  --tools LIST         the tools to run, comma separated (observatory,aircraft,...)
  --radio-hosts LIST   more radio hosts, "name=host:port,..."
  --images WAY         where the images come from: download (from ghcr.io) or build
  --yes                take every default and ask nothing
  --no-build           use the images already here: neither download nor build
EOF
}

# --- Saying and asking -------------------------------------------------------

# Colours, on a terminal only (NO_COLOR=1 turns them off): steps in cyan, questions
# in bold with the suggested answer in cyan, ticked tools in green, warnings in yellow
# and failures in red.
if [ -t 1 ] && [ -z "${NO_COLOR:-}" ] && [ "${TERM:-dumb}" != dumb ]; then
	BOLD=$'\033[1m' DIM=$'\033[2m' RED=$'\033[31m' GREEN=$'\033[32m' YELLOW=$'\033[33m' CYAN=$'\033[36m' PLAIN=$'\033[0m'
else
	BOLD="" DIM="" RED="" GREEN="" YELLOW="" CYAN="" PLAIN=""
fi

say() { printf '%s\n' "$*"; }
warn() { printf '%s%s%s\n' "$YELLOW" "$*" "$PLAIN"; }
good() { printf '%s%s%s\n' "$GREEN" "$*" "$PLAIN"; }
step() { printf '\n%s== %s%s\n' "$BOLD$CYAN" "$1" "$PLAIN"; }
die() { printf '\n%s%s%s\n' "$RED" "$*" "$PLAIN" >&2; exit 1; }

trim() {
	local s=$1
	s=${s#"${s%%[![:space:]]*}"}
	s=${s%"${s##*[![:space:]]}"}
	printf '%s' "$s"
}

# read_line reads one answer into REPLY.
read_line() {
	local line
	if ! IFS= read -r line && [ -z "$line" ]; then
		die "No answer: the input was closed (use --yes and the flags to install without questions)."
	fi
	REPLY=$(trim "$line")
}

# ask QUESTION DEFAULT: the answer goes in ANSWER; Enter keeps the default.
ask() {
	if [ -n "$YES" ]; then ANSWER=$2; return; fi
	if [ -n "$2" ]; then printf '%s%s%s [%s%s%s]: ' "$BOLD" "$1" "$PLAIN" "$CYAN" "$2" "$PLAIN"; else printf '%s%s%s: ' "$BOLD" "$1" "$PLAIN"; fi
	read_line
	ANSWER=${REPLY:-$2}
}

# confirm QUESTION y|n: succeeds on yes.
confirm() {
	local def=$2 hint="y/N"
	[ "$def" = y ] && hint="Y/n"
	if [ -n "$YES" ]; then [ "$def" = y ]; return; fi
	while :; do
		printf '%s%s%s [%s%s%s]: ' "$BOLD" "$1" "$PLAIN" "$CYAN" "$hint" "$PLAIN"
		read_line
		case $(printf '%s' "$REPLY" | tr '[:upper:]' '[:lower:]') in
		"") [ "$def" = y ]; return ;;
		y | yes) return 0 ;;
		n | no) return 1 ;;
		esac
	done
}

# choose QUESTION DEFAULT "value|label"...: the value picked goes in ANSWER.
choose() {
	local question=$1 def=$2 i=0 defn=0 mark opt
	shift 2
	local opts=("$@")
	if [ -n "$YES" ]; then ANSWER=$def; return; fi
	printf '%s%s%s\n' "$BOLD" "$question" "$PLAIN"
	for opt in "$@"; do
		i=$((i + 1))
		if [ "${opt%%|*}" = "$def" ]; then
			defn=$i
			printf ' %s* %s  %s%s\n' "$CYAN" "$i" "${opt#*|}" "$PLAIN"
		else
			say "   $i  ${opt#*|}"
		fi
	done
	while :; do
		ask "Number" "$defn"
		case $ANSWER in *[!0-9]* | "") continue ;; esac
		if [ "$ANSWER" -ge 1 ] && [ "$ANSWER" -le $# ]; then
			opt=${opts[$((ANSWER - 1))]}
			ANSWER=${opt%%|*}
			return
		fi
	done
}

# secret QUESTION: reads a line into REPLY without showing it on a terminal.
secret() {
	printf '%s%s%s: ' "$BOLD" "$1" "$PLAIN"
	if [ -t 0 ]; then
		stty -echo
		read_line
		stty echo
		printf '\n'
	else
		read_line
	fi
}

first_of() {
	local v
	for v in "$@"; do
		if [ -n "$v" ]; then printf '%s' "$v"; return; fi
	done
}

# --- Lists of words ----------------------------------------------------------

has() { case " $1 " in *" $2 "*) return 0 ;; esac; return 1; } # has "a b c" b
split_list() { printf '%s' "$1" | tr ',' '\n' | while IFS= read -r f || [ -n "$f" ]; do f=$(trim "$f"); [ -n "$f" ] && printf '%s\n' "$f"; done; }

# tool_ids splits a list of tool IDs, giving the connectors' names before 0.3.0 their new ones
# (flight-feeds, ship-feeds), so an older .env keeps its trackers on.
tool_ids() { split_list "$1" | sed 's/^flight-feeds$/aircraft-feeds/; s/^ship-feeds$/vessel-feeds/'; }

tool_index() {
	local i
	for i in "${!TOOL_IDS[@]}"; do
		if [ "${TOOL_IDS[$i]}" = "$1" ]; then printf '%s' "$i"; return 0; fi
	done
	return 1
}
tool_name() { local i; i=$(tool_index "$1") && printf '%s' "${TOOL_NAMES[$i]}"; }
tool_flag() { local i; i=$(tool_index "$1") && has "${TOOL_FLAGS[$i]}" "$2"; }

# offered lists the tools this kind of station can run.
offered() {
	local i
	for i in "${!TOOL_IDS[@]}"; do
		printf '%s ' "${TOOL_IDS[$i]}"
	done
}

# in_order sorts tool IDs as the list shows them and drops unknown ones.
in_order() {
	local id out=""
	for id in "${TOOL_IDS[@]}"; do has "$1" "$id" && out="$out $id"; done
	printf '%s' "${out# }"
}

# --- Network -----------------------------------------------------------------

# with_timeout SECONDS COMMAND...: stops the command when the time is up.
with_timeout() {
	local secs=$1 pid killer rc
	shift
	"$@" &
	pid=$!
	(
		n=0
		while [ $n -lt "$secs" ] && kill -0 "$pid" 2>/dev/null; do sleep 1; n=$((n + 1)); done
		kill "$pid" 2>/dev/null
	) >/dev/null 2>&1 &
	killer=$!
	{ wait "$pid"; } 2>/dev/null
	rc=$?
	kill "$killer" 2>/dev/null
	wait "$killer" 2>/dev/null
	return $rc
}

tcp_try() { (exec 3<>"/dev/tcp/$1/$2") 2>/dev/null; }

# listening HOST PORT: something answers there.
listening() { with_timeout 3 tcp_try "$1" "$2"; }

port_free() { ! listening 127.0.0.1 "$1"; }

# reachable HOST: an https server out there answers. The bash of macOS is killed
# when /dev/tcp has to look a name up, so curl or nc go first.
reachable() {
	if command -v curl >/dev/null 2>&1; then
		curl -s -o /dev/null --connect-timeout 3 --max-time 6 "https://$1/"
	elif command -v nc >/dev/null 2>&1; then
		nc -z -w 3 "$1" 443 >/dev/null 2>&1
	else
		listening "$1" 443
	fi
}

# http_get PATH: the body of a 200 answer from Labs on this computer.
http_fetch() {
	exec 3<>"/dev/tcp/127.0.0.1/$PORT" || return 1
	printf 'GET %s HTTP/1.0\r\nHost: localhost\r\nAuthorization: Bearer %s\r\nConnection: close\r\n\r\n' "$1" "$TOKEN" >&3
	cat <&3
	exec 3>&-
}
http_get() {
	local out="$TMP/http"
	with_timeout 5 http_fetch "$1" >"$out" 2>/dev/null || return 1
	head -n 1 "$out" | grep -q '^HTTP/[0-9.]* 200' || return 1
	awk 'body { print } /^\r?$/ { body = 1 }' "$out"
}

# lan_addresses lists this computer's IPv4 addresses on the local network.
lan_addresses() {
	{
		if command -v ip >/dev/null 2>&1; then
			ip -4 -o addr show | awk '{ sub(/\/.*/, "", $4); print $4 }'
		else
			ifconfig 2>/dev/null | awk '$1 == "inet" { print $2 }'
		fi
	} | grep -E '^(10\.|192\.168\.|172\.(1[6-9]|2[0-9]|3[01])\.)'
}

free_gb() { df -Pk "$1" 2>/dev/null | awk 'NR == 2 { print int($4 / 1048576) }'; }

# --- The antenna's location --------------------------------------------------

# parse_location TEXT reads "52.31,4.77", "52.31 4.77" or a grid square (JO22,
# JO22hh, JO22hh45) into LAT and LON. A grid square gives the middle of the square.
parse_location() {
	local out
	out=$(awk -v s="$1" '
	function pos(set, c) { return index(set, c) - 1 }
	BEGIN {
		gsub(/^[ \t]+|[ \t]+$/, "", s)
		n = split(s, f, /[ ,;]+/)
		num = "^[-+]?([0-9]+[.]?[0-9]*|[.][0-9]+)$"
		if (n == 2) {
			if (f[1] !~ num || f[2] !~ num) { print "err \"" s "\" is not a latitude and longitude"; exit }
			lat = f[1] + 0; lon = f[2] + 0
			if (lat < -90 || lat > 90 || lon < -180 || lon > 180) { print "err latitude goes from -90 to 90 and longitude from -180 to 180"; exit }
			printf "ok %.10f %.10f\n", lat, lon; exit
		}
		bad = "err \"" s "\" is neither a latitude and longitude nor a grid square such as JO22hh"
		g = toupper(s); L = length(g)
		if (L != 4 && L != 6 && L != 8) { print bad; exit }
		field = "ABCDEFGHIJKLMNOPQR"; sub_ = "ABCDEFGHIJKLMNOPQRSTUVWX"; dig = "0123456789"
		a = pos(field, substr(g, 1, 1)); b = pos(field, substr(g, 2, 1))
		c = pos(dig, substr(g, 3, 1)); d = pos(dig, substr(g, 4, 1))
		if (a < 0 || b < 0 || c < 0 || d < 0) { print bad; exit }
		lon = a * 20 + c * 2; lat = b * 10 + d; w = 2; h = 1
		if (L >= 6) {
			a = pos(sub_, substr(g, 5, 1)); b = pos(sub_, substr(g, 6, 1))
			if (a < 0 || b < 0) { print bad; exit }
			w /= 24; h /= 24; lon += a * w; lat += b * h
		}
		if (L == 8) {
			a = pos(dig, substr(g, 7, 1)); b = pos(dig, substr(g, 8, 1))
			if (a < 0 || b < 0) { print bad; exit }
			w /= 10; h /= 10; lon += a * w; lat += b * h
		}
		printf "ok %.10f %.10f\n", lat + h / 2 - 90, lon + w / 2 - 180
	}')
	case $out in
	"ok "*) set -- $out; LAT=$2; LON=$3 ;;
	*) LOCATION_ERROR=${out#err }; return 1 ;;
	esac
}

# describe_location LAT LON repeats a point back in both forms, so a swapped sign is caught.
describe_location() {
	awk -v lat="$1" -v lon="$2" '
	function clamp(v, hi) { return v < 0 ? 0 : (v > hi ? hi : v) }
	BEGIN {
		x = clamp(lon + 180, 359.9999); y = clamp(lat + 90, 179.9999)
		up = "ABCDEFGHIJKLMNOPQRSTUVWX"; low = "abcdefghijklmnopqrstuvwx"
		grid = substr(up, int(x / 20) + 1, 1) substr(up, int(y / 10) + 1, 1) \
			int((x % 20) / 2) int(y % 10) \
			substr(low, int((x % 2) * 12) + 1, 1) substr(low, int((y % 1) * 24) + 1, 1)
		printf "%.4f %s, %.4f %s, grid square %s\n", (lat < 0 ? -lat : lat), (lat < 0 ? "S" : "N"), (lon < 0 ? -lon : lon), (lon < 0 ? "W" : "E"), grid
	}'
}

# --- The .env file -----------------------------------------------------------
# Lines the wizard does not set (comments, other settings) are kept as they were.

ENV_LINES=()

env_key() { # the key of a setting line, or nothing
	local s
	s=$(trim "$1")
	case $s in "" | "#"*) return ;; esac
	s=${s#export }
	case $s in *=*) trim "${s%%=*}" ;; esac
}

env_value() { # the value of a setting line, unquoted
	local v
	v=$(trim "${1#*=}")
	case $v in
	\"*\")
		v=${v#\"}; v=${v%\"}
		printf '%s' "$v" | sed -e 's/\\"/"/g' -e 's/\\\\/\\/g'; return ;;
	\'*\')
		v=${v#\'}; v=${v%\'} ;;
	*" #"*)
		v=$(trim "${v%% #*}") ;;
	esac
	printf '%s' "$v"
}

read_env() {
	local line
	ENV_LINES=()
	[ -f "$1" ] || return 0
	while IFS= read -r line || [ -n "$line" ]; do ENV_LINES+=("$line"); done <"$1"
}

env_get() {
	local line value=""
	for line in ${ENV_LINES[@]+"${ENV_LINES[@]}"}; do
		[ "$(env_key "$line")" = "$1" ] && value=$(env_value "$line")
	done
	printf '%s' "$value"
}

# env_set KEY VALUE changes the line of the key, or adds one at the end.
env_set() {
	local line="$1=$2" i
	case $2 in
	*\'*) line="$1=\"$(printf '%s' "$2" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g')\"" ;;
	*[[:space:]#\"\$\\]*) line="$1='$2'" ;; # single quotes: compose takes it as written
	esac
	for i in ${ENV_LINES[@]+"${!ENV_LINES[@]}"}; do
		if [ "$(env_key "${ENV_LINES[$i]}")" = "$1" ]; then
			ENV_LINES[$i]=$line
			return
		fi
	done
	ENV_LINES+=("$line")
}

# write_env saves the file, keeping the one it replaces as .env.bak.
write_env() {
	(
		umask 077
		[ -f "$ENV_PATH" ] && cp "$ENV_PATH" "$ENV_PATH.bak"
		printf '%s\n' "${ENV_LINES[@]}" >"$ENV_PATH"
	)
}

# --- Docker ------------------------------------------------------------------

# compose runs docker compose in the Labs folder as project "labs", with the
# compose files this computer needs.
compose() { (cd "$DIR" && COMPOSE_PROJECT_NAME=$PROJECT COMPOSE_FILE=$FILES DIPHY_IMAGES=$IMAGES DIPHY_PLATFORM=$PLATFORM docker compose "$@"); }

compose_run() { compose "$@" || die "docker compose $* did not finish."; }

# running SERVICE: the service has a running container.
running() { [ -n "$(compose ps --status running --quiet "$1" 2>/dev/null)" ]; }

volume_exists() { docker volume inspect "${PROJECT}_$1" >/dev/null 2>&1; }

# find_radios REMOTE lists the radios with SoapySDRUtil in the radios image into
# $TMP/radios, one "driver<TAB>description" a line. With REMOTE empty it looks at the USB radios of
# this computer (Linux); otherwise it asks the SoapySDRServer at REMOTE
# ("host:port") over SoapyRemote, which also shows that the server answers.
find_radios() {
	local remote=$1 find="--find"
	local args=(run --rm --platform "$PLATFORM" --entrypoint SoapySDRUtil)
	if [ -z "$remote" ]; then
		args+=(-v /dev/bus/usb:/dev/bus/usb --device-cgroup-rule "c 189:* rmw")
	else
		args+=(--add-host host.docker.internal:host-gateway)
		find="--find=driver=remote,remote=tcp://$remote"
	fi
	if ! with_timeout 60 docker "${args[@]}" "$RADIOS_IMAGE" "$find" >"$TMP/find" 2>"$TMP/find.err"; then
		FIND_ERROR=$(tail -n 3 "$TMP/find.err" | tr '\n' ' ')
		FIND_ERROR=${FIND_ERROR:-it did not answer in time}
		return 1
	fi
	# A device found over SoapyRemote has driver "remote" and its own driver in
	# remote:driver. Looking at USB, the remote module also looks around the
	# network; only the USB radios count there.
	awk -v usb="$([ -z "$remote" ] && echo 1)" '
	function flush() {
		if (!open || (usb && drv == "remote")) return
		s = label != "" ? label : drv
		if (serial != "" && index(s, serial) == 0) s = s ", serial " serial
		print drv "\t" s
	}
	/^[ \t]*Found device/ { flush(); open = 1; drv = label = serial = ""; next }
	open && index($0, "=") {
		k = $0; sub(/=.*/, "", k); gsub(/^[ \t]+|[ \t]+$/, "", k)
		v = $0; sub(/^[^=]*=/, "", v); gsub(/^[ \t]+|[ \t]+$/, "", v)
		if (k == "driver" && drv == "") drv = v
		else if (k == "remote:driver") drv = v
		else if (k == "label") label = v
		else if (k == "serial") serial = v
	}
	END { flush() }' "$TMP/find" >"$TMP/radios"
}

# --- The steps ---------------------------------------------------------------

open_folder() {
	if [ -z "$DIR" ]; then
		DIR=.
		[ ! -f docker-compose.yml ] && [ -f labs/docker-compose.yml ] && DIR=labs
	fi
	DIR=$(cd "$DIR" 2>/dev/null && pwd) || die "No folder $DIR."
	[ -f "$DIR/docker-compose.yml" ] || die "No docker-compose.yml in $DIR: run this in the Labs folder, or give it with --dir."
	FILES=docker-compose.yml
	PLATFORM=linux/amd64 # the images' platform (DIPHY_PLATFORM in docker-compose.yml)
	if [ "$OS" = Darwin ] && [ "$(sysctl -n hw.optional.arm64 2>/dev/null)" = 1 ]; then
		PLATFORM=linux/arm64 # Apple Silicon runs every image natively
	elif [ "$OS" = Linux ]; then
		case $(uname -m) in aarch64 | arm64) PLATFORM=linux/arm64 ;; esac # a Raspberry Pi with a 64-bit OS
	fi
	ENV_PATH="$DIR/.env"
	read_env "$ENV_PATH"
	say "Diphy Labs setup, in $DIR"
	if [ -n "$(env_get DIPHY_MODE)" ]; then
		say "This station was set up before. Its answers are the defaults: press Enter to keep one."
	fi
}

check_machine() {
	step "Checking this computer"
	case $OS in
	Linux)
		case $(uname -m) in
		x86_64 | amd64 | aarch64 | arm64) ;;
		armv6l | armv7l) die "Diphy Labs needs a 64-bit system, and this one is 32-bit. On a Raspberry Pi, install the 64-bit Raspberry Pi OS." ;;
		*) die "Diphy Labs images are built for x86-64 and arm64, not $(uname -m)." ;;
		esac ;;
	Darwin) ;;
	*) die "Diphy Labs installs on Linux or macOS." ;;
	esac
	command -v docker >/dev/null 2>&1 || die "Docker is not installed: see https://docs.docker.com/engine/install/"
	docker info --format '{{.ServerVersion}}' >/dev/null 2>"$TMP/docker.err" ||
		die "Docker is not running: $(tail -n 1 "$TMP/docker.err")"
	docker compose version >/dev/null 2>&1 || die "Docker Compose is missing: install the docker compose plugin."
	good "Docker and Compose are running."

	local gb
	gb=$(free_gb "$DIR")
	if [ -n "$gb" ] && [ "$gb" -lt 20 ]; then
		warn "Only $gb GB are free here. The images take about 15 GB, and the tools keep what they hear."
	fi
}

# check_internet looks for the hosts that downloading or building the images needs.
check_internet() {
	[ -n "$NO_BUILD" ] && return
	local host missing="" hosts="registry-1.docker.io deb.debian.org github.com" # a build: base images, Debian packages, sources
	[ "$IMAGES_FROM" = download ] && hosts="ghcr.io $hosts" # a download still builds what is not published
	for host in $hosts; do
		reachable "$host" || missing="$missing, $host"
	done
	if [ -n "$missing" ]; then
		die "Installing needs internet to get the images, and ${missing#, } cannot be reached. Once installed, the station runs without it."
	fi
	good "The internet answers."
}

# ask_images asks whether to download the images CI publishes or to build them here.
ask_images() {
	step "Where the images come from"
	local def=download
	case $(env_get DIPHY_IMAGES) in "" | "$GHCR_IMAGES") ;; *) def=build ;; esac
	if [ -n "$OPT_IMAGES" ]; then
		case $OPT_IMAGES in download | build) IMAGES_FROM=$OPT_IMAGES ;; *) die "--images is download or build." ;; esac
	else
		choose "Download the images, or build them here?" "$def" \
			"download|Download the published ones from ghcr.io: a few minutes" \
			"build|Build them from this folder: ten minutes or more, for changing the code"
		IMAGES_FROM=$ANSWER
	fi
	if [ "$IMAGES_FROM" = download ]; then IMAGES=$GHCR_IMAGES; else IMAGES=$LOCAL_IMAGES; fi
	RADIOS_IMAGE=${IMAGES}radios:latest
}

# pull_image IMAGE downloads one published image for this computer's platform.
pull_image() {
	say "  $1"
	docker pull --quiet --platform "$PLATFORM" "$1" >/dev/null 2>"$TMP/pull.err" && return
	case $(cat "$TMP/pull.err") in
	*denied* | *unauthorized* | *authentication*)
		die "ghcr.io refused $1: no release has published it yet, or Docker has an old
ghcr.io login (docker logout ghcr.io clears it). Run this again, or run it with --images build." ;;
	esac
	die "Could not download $1: $(tail -n 1 "$TMP/pull.err")"
}

# get_radios downloads or builds the radios image when it is missing, since looking for
# real radios runs SoapySDRUtil in it. Everything else comes after the summary.
get_radios() {
	[ -n "$NO_BUILD" ] || [ "$MODE" = sim ] && return
	docker image inspect "$RADIOS_IMAGE" >/dev/null 2>&1 && return
	if [ "$IMAGES_FROM" = download ]; then
		step "Downloading the radios image, to look for radios"
		pull_image "$RADIOS_IMAGE"
	else
		step "Building the radios image, to look for radios"
		compose_run build radios
	fi
}

ask_mode() {
	step "How this station runs"
	local def
	def=$(first_of "$OPT_MODE" "$(env_get DIPHY_MODE)")
	local own="linux|Linux, with the radios plugged into this computer"
	if [ "$OS" = Darwin ]; then
		own="macos|macOS, with SoapySDRServer installed natively (Docker on a Mac cannot reach USB)"
		case $def in "" | linux) def=macos ;; esac
	else
		case $def in "" | macos) def=linux ;; esac
	fi
	if [ -n "$OPT_MODE" ]; then
		[ "$OPT_MODE" = sim ] || [ "$OPT_MODE" = "${own%%|*}" ] || die "--mode $OPT_MODE does not run on this computer."
		MODE=$OPT_MODE
		return
	fi
	choose "Which one is this station?" "$def" "$own" "sim|The simulator: three simulated radios, no hardware"
	MODE=$ANSWER
}

# look NAME REMOTE lists the radios of one radio host ("" for this computer's USB radios).
look() {
	local name=$1 remote=$2 found
	if ! find_radios "$remote"; then
		[ -z "$remote" ] && die "Could not look for USB radios: $FIND_ERROR"
		warn "$name ($remote) does not answer: $FIND_ERROR"
		return
	fi
	found=$(cat "$TMP/radios")
	if [ -z "$found" ]; then
		warn "$name: no radio."
		return
	fi
	while IFS="$(printf '\t')" read -r driver desc; do
		say "$name: $desc"
		RADIO_COUNT=$((RADIO_COUNT + 1))
		RADIO_DRIVERS="$RADIO_DRIVERS $driver"
	done <<EOF
$found
EOF
}

# wait_for_mac_server makes sure SoapySDRServer runs on this Mac, and says whether it does.
wait_for_mac_server() {
	local server="$HOME/.diphy/soapy/bin/SoapySDRServer"
	while ! listening 127.0.0.1 "$SOAPY_PORT"; do
		if [ ! -x "$server" ]; then
			warn "SoapySDRServer is not installed. radios/macos/install-soapyremote.sh installs it with Homebrew."
			confirm "Run it now?" y || return 1
			if ! (cd "$DIR" && bash radios/macos/install-soapyremote.sh); then
				say "The install did not finish."
				return 1
			fi
			continue
		fi
		warn "SoapySDRServer is installed but not running. Start it in another terminal and leave it running:"
		say "  $server --bind=0.0.0.0:$SOAPY_PORT"
		[ -n "$YES" ] && return 1
		confirm "Look again?" y || return 1
	done
}

find_station_radios() {
	step "Looking for radios"
	local h addr name
	HOSTS=()
	RADIO_COUNT=0
	RADIO_DRIVERS=""
	while IFS= read -r h; do
		[ -n "$h" ] && [ "$h" != "$THIS_COMPUTER" ] && [ "$h" != "$SIMULATOR" ] && HOSTS+=("$h")
	done <<EOF
$(split_list "$(env_get RADIO_HOSTS)")
EOF
	while IFS= read -r h; do
		[ -n "$h" ] && ! printf '%s\n' ${HOSTS[@]+"${HOSTS[@]}"} | grep -qxF "$h" && HOSTS+=("$h")
	done <<EOF
$(split_list "$OPT_RADIO_HOSTS")
EOF

	case $MODE in
	sim)
		say "The simulator has three radios, sim-a, sim-b and sim-c. They carry aircraft, ships, broadcast stations, sensors and more."
		return ;;
	macos)
		wait_for_mac_server && look "This computer" "host.docker.internal:$SOAPY_PORT" ;;
	linux)
		# A radio server already running here (an earlier install) holds the radios: ask it.
		if listening 127.0.0.1 "$SOAPY_PORT"; then
			look "This computer" "host.docker.internal:$SOAPY_PORT"
		else
			look "This computer" ""
		fi ;;
	esac
	for h in ${HOSTS[@]+"${HOSTS[@]}"}; do look "${h%%=*}" "${h#*=}"; done
	while [ "$RADIO_COUNT" -eq 0 ]; do
		choose "No radio was found. What now?" none \
			"host|Add a radio host on the network (a computer running SoapySDRServer)" \
			"sim|Use the simulator instead" \
			"none|Go on without radios, and add them later in Labs"
		case $ANSWER in
		sim)
			MODE=sim
			say "The simulator it is: three simulated radios."
			return ;;
		none) return ;;
		esac
		ask "Its address, host:port" ""
		addr=$ANSWER
		case $addr in *:*) ;; *) addr="$addr:$SOAPY_PORT" ;; esac
		ask "A name for it" "Radio host $((${#HOSTS[@]} + 1))"
		name=$ANSWER
		HOSTS+=("$name=$addr")
		look "$name" "$addr"
	done
}

hackrf() { [ "$MODE" = sim ] || has "$RADIO_DRIVERS" hackrf; }

# with_needs adds what the chosen tools need, and says what it added.
with_needs() {
	local changed=1 id n i
	while [ -n "$changed" ]; do
		changed=""
		for id in $CHOSEN; do
			i=$(tool_index "$id") || continue
			for n in ${TOOL_NEEDS[$i]}; do
				if ! has "$CHOSEN" "$n"; then
					CHOSEN="$CHOSEN $n"
					say "$(tool_name "$id") needs $(tool_name "$n"), so it is on too."
					changed=1
				fi
			done
		done
	done
	CHOSEN=$(in_order "$CHOSEN")
}

# drop_needing unticks the tools that need one just unticked.
drop_needing() {
	local gone=$1 other i
	for other in $CHOSEN; do
		has "$CHOSEN" "$other" || continue
		i=$(tool_index "$other") || continue
		if has "${TOOL_NEEDS[$i]}" "$gone"; then
			CHOSEN=$(in_order "$(printf ' %s ' "$CHOSEN" | sed "s/ $other / /")")
			say "${TOOL_NAMES[$i]} needs $(tool_name "$gone"), so it is off too."
			drop_needing "$other"
		fi
	done
}

pick_tools() {
	step "The tools to run"
	local list id i n f mark note gb
	list=$(offered)
	if [ -n "$OPT_TOOLS" ]; then
		CHOSEN=$(tool_ids "$OPT_TOOLS" | tr '\n' ' ')
	elif [ -n "$(env_get DIPHY_TOOLS)" ]; then
		CHOSEN=$(tool_ids "$(env_get DIPHY_TOOLS)" | tr '\n' ' ')
	else
		CHOSEN=""
		for id in $list; do
			tool_flag "$id" off && continue
			tool_flag "$id" hackrf && ! hackrf && continue
			CHOSEN="$CHOSEN $id"
		done
	fi
	for id in $CHOSEN; do
		has "$list" "$id" || die "\"$id\" is not a tool this station can run."
	done
	[ -z "$YES" ] && say "Only the tools marked [x] are installed."
	while :; do
		with_needs
		n=0
		for id in $list; do
			n=$((n + 1))
			i=$(tool_index "$id")
			note=${TOOL_NOTES[$i]}
			tool_flag "$id" hackrf && ! hackrf && note="needs a HackRF, and none was found"
			[ -n "$note" ] && note="  ($note)"
			if has "$CHOSEN" "$id"; then
				printf ' %s[x] %2d  %s%s%s%s\n' "$GREEN" "$n" "$BOLD" "${TOOL_NAMES[$i]}" "$PLAIN" "$note"
			else
				printf ' %s[ ] %2d  %s%s%s\n' "$DIM" "$n" "${TOOL_NAMES[$i]}" "$note" "$PLAIN"
			fi
		done
		ask "Type numbers to change their marks (such as 6 8), or press Enter to go on" ""
		[ -z "$ANSWER" ] && break
		for f in $(printf '%s' "$ANSWER" | tr ',' ' '); do
			id=""
			case $f in *[!0-9]*) ;; *) id=$(printf '%s\n' $list | sed -n "${f}p" 2>/dev/null) ;; esac
			if [ -z "$id" ]; then
				warn "$f is not on the list."
				continue
			fi
			if has "$CHOSEN" "$id"; then
				CHOSEN=$(in_order "$(printf ' %s ' "$CHOSEN" | sed "s/ $id / /")")
				drop_needing "$id"
			else
				CHOSEN="$CHOSEN $id"
			fi
		done
	done
	if has "$CHOSEN" satellites; then
		gb=$(free_gb "$DIR")
		if [ -n "$gb" ] && [ "$gb" -lt 60 ]; then
			warn "Satellites may keep up to 50 GB, and $gb GB are free here. SATELLITES_MAX_GB in .env sets a smaller limit."
		fi
	fi
}

# get_images downloads or builds the database, Labs, the radios and the chosen tools.
# Downloading, anything CI does not publish is still built here.
get_images() {
	[ -n "$NO_BUILD" ] && return
	if [ "$IMAGES_FROM" = build ]; then
		step "Building the images: the database, Labs, the radios and the tools"
		compose_run build db labs radios $CHOSEN
		return
	fi
	step "Downloading the images: the database, Labs, the radios and the tools"
	local s img images here=""
	images=$(compose config --images db labs radios $CHOSEN 2>"$TMP/config.err") ||
		die "docker compose could not read the services: $(tail -n 1 "$TMP/config.err")"
	for img in $(printf '%s\n' "$images" | sort -u); do
		case $img in "$GHCR_IMAGES"*) pull_image "$img" ;; esac
	done
	# A service's list also names what it depends on, all of it published, so a local
	# name in it is the service's own.
	for s in $CHOSEN; do
		compose config --images "$s" 2>/dev/null | grep -qv "^$GHCR_IMAGES" && here="$here $s"
	done
	if [ -n "$here" ]; then
		step "Building what is not published:$here"
		compose_run build $here
	fi
}

ask_location() {
	step "Where the antenna is"
	local def=$OPT_LOCATION
	[ -z "$def" ] && [ -n "$(env_get RECEIVER_LAT)" ] && def="$(env_get RECEIVER_LAT),$(env_get RECEIVER_LON)"
	[ -z "$def" ] && [ "$MODE" = sim ] && def="$DEFAULT_LAT,$DEFAULT_LON"
	if [ -n "$YES" ] && [ -z "$def" ]; then die "The antenna location is needed: give it with --location."; fi
	if [ -z "$YES" ]; then
		say "A latitude and longitude such as 52.31,4.77, or a grid square such as JO22hh."
		say "The tools use it for ranges, maps and satellite passes. It can be refined later in Labs."
	fi
	while :; do
		ask "Location" "$def"
		if ! parse_location "$ANSWER"; then
			[ -n "$YES" ] && die "$LOCATION_ERROR"
			say "$LOCATION_ERROR"
			continue
		fi
		say "That is $(describe_location "$LAT" "$LON")."
		confirm "Is that right?" y && return
	done
}

ask_password() {
	step "The database password"
	local current made="" a
	current=$(env_get POSTGRES_PASSWORD)
	volume_exists pgdata && made=1
	[ -z "$current" ] && [ -n "$made" ] && current=observatory # the database was made with the compose default
	PASSWORD=""
	if [ -n "$OPT_PASSWORD" ]; then
		PASSWORD=$OPT_PASSWORD
	elif [ -n "$current" ] && confirm "Keep the database password?" y; then
		PASSWORD=$current
		return
	fi
	if [ -z "$PASSWORD" ]; then
		if confirm "Make a password? It is kept in .env, so you never need to type it" y; then
			PASSWORD=$(LC_ALL=C tr -dc 'A-Z2-7' </dev/urandom | head -c 26)
		fi
		while [ -z "$PASSWORD" ]; do
			secret "Password"
			a=$REPLY
			secret "Again"
			if [ -n "$a" ] && [ "$a" = "$REPLY" ]; then
				PASSWORD=$a
			else
				warn "They differ or are empty. Once more."
			fi
		done
	fi
	if [ -n "$made" ] && [ "$PASSWORD" != "$current" ]; then
		warn "The database already exists, and it keeps the password it was made with."
		warn "A new one here would lock the tools out of it, unless you change it inside the database too."
		confirm "Keep the old password instead?" y && PASSWORD=$current
	fi
}

# new_password asks for the account's password (twice, unseen), or makes one with --yes.
new_password() {
	local a
	if [ -n "$YES" ]; then
		ACCOUNT_PASSWORD=$(LC_ALL=C tr -dc 'a-km-z2-9' </dev/urandom | head -c 16)
		MADE_PASSWORD=1
		return
	fi
	while :; do
		secret "Password for $ACCOUNT (at least 8 characters)"
		a=$REPLY
		secret "Again"
		if [ ${#a} -ge 8 ] && [ "$a" = "$REPLY" ]; then
			ACCOUNT_PASSWORD=$a
			return
		fi
		warn "They differ or are shorter than 8 characters. Once more."
	done
}

ask_account() {
	step "Who signs in"
	local saved
	saved=$(env_get LABS_USER)
	say "Every page of Labs needs someone signed in. More people can be added later with"
	say "  docker compose exec labs diphy user set NAME"
	while :; do
		ask "Name to sign in with" "$(first_of "$OPT_USER" "$saved" operator)"
		ACCOUNT=$(printf '%s' "$ANSWER" | tr '[:upper:]' '[:lower:]')
		[[ $ACCOUNT =~ ^[a-z0-9][a-z0-9._@-]{0,63}$ ]] && break
		[ -n "$YES" ] && die "--user takes letters, digits and . _ @ -, not \"$ACCOUNT\"."
		say "A name is letters, digits and . _ @ -, starting with a letter or digit."
	done
	ACCOUNT_PASSWORD="" MADE_PASSWORD=""
	if [ -n "$OPT_USER_PASSWORD" ]; then
		[ ${#OPT_USER_PASSWORD} -ge 8 ] || die "--user-password needs at least 8 characters."
		ACCOUNT_PASSWORD=$OPT_USER_PASSWORD
	elif [ "$ACCOUNT" = "$saved" ] && confirm "Keep the password of $ACCOUNT?" y; then
		: # kept; set_account checks the account is there
	else
		new_password
	fi
}

ask_port() {
	local saved ours=""
	saved=$(first_of "$(env_get HTTP_PORT)" 8080)
	PORT=$(first_of "$OPT_PORT" "$saved")
	[ "$PORT" = "$saved" ] && running labs && ours=1
	while [ -z "$ours" ] && ! port_free "$PORT"; do
		[ -n "$YES" ] && die "Port $PORT is taken: give another with --port."
		step "The web port"
		ask "Port $PORT is taken. Which port should Labs use" 8081
		PORT=$ANSWER
	done
}

radio_hosts() {
	local base=$THIS_COMPUTER h out
	[ "$MODE" = sim ] && base=$SIMULATOR
	out=$base
	for h in ${HOSTS[@]+"${HOSTS[@]}"}; do out="$out,$h"; done
	printf '%s' "$out"
}

# answer LABEL VALUE is one row of the summary.
answer() { printf '%s%-12s%s %s%s%s\n' "$DIM" "$1" "$PLAIN" "$BOLD" "$2" "$PLAIN"; }

summary() {
	step "Summary"
	local station names="" id profiles=""
	case $MODE in
	linux) station="Linux with USB radios" ;;
	macos) station="macOS with SoapySDRServer" ;;
	sim) station="the simulator" ;;
	esac
	for id in $CHOSEN; do names="$names, $(tool_name "$id")"; done
	names=${names#, }
	answer "Station" "$station"
	answer "Radio hosts" "$(radio_hosts | sed 's/,/, /g')"
	if [ "$MODE" = sim ]; then answer Radios "three simulated"; else answer Radios "$RADIO_COUNT found"; fi
	answer Tools "${names:-none}"
	answer Antenna "$(describe_location "$LAT" "$LON")"
	answer "Sign in as" "$ACCOUNT"
	answer "Web port" "$PORT"
	if [ -n "$NO_BUILD" ]; then answer Images "the ones already here"
	elif [ "$IMAGES_FROM" = download ]; then answer Images "downloaded from ghcr.io"
	else answer Images "built here"; fi
	if ! confirm "Save this to .env, get the images and start the station?" y; then
		say "Nothing was changed."
		exit 0
	fi

	[ ${#ENV_LINES[@]} -eq 0 ] && ENV_LINES=("# Written by setup.sh. Run it again to change these answers.")
	# Each tool is its own compose profile, so a plain "docker compose up" starts only these.
	case $MODE in linux) profiles=radios ;; sim) profiles=sim ;; esac
	for id in $CHOSEN; do profiles="${profiles:+$profiles,}$id"; done
	env_set COMPOSE_PROJECT_NAME "$PROJECT"
	env_set COMPOSE_FILE "$FILES"
	env_set COMPOSE_PROFILES "$profiles"
	env_set DIPHY_MODE "$MODE"
	env_set DIPHY_TOOLS "$(printf '%s' "$CHOSEN" | tr ' ' ',')"
	env_set DIPHY_IMAGES "$IMAGES"
	env_set DIPHY_PLATFORM "$PLATFORM"
	env_set RADIO_HOSTS "$(radio_hosts)"
	env_set RECEIVER_LAT "$(printf '%.5f' "$LAT")"
	env_set RECEIVER_LON "$(printf '%.5f' "$LON")"
	env_set POSTGRES_PASSWORD "$PASSWORD"
	# The station's token: Labs and the tools prove themselves to each other with it.
	TOKEN=$(env_get LABS_TOKEN)
	[ ${#TOKEN} -ge 32 ] || TOKEN=$(LC_ALL=C tr -dc 'A-Za-z0-9' </dev/urandom | head -c 48)
	env_set LABS_TOKEN "$TOKEN"
	env_set LABS_USER "$ACCOUNT"
	env_set HTTP_PORT "$PORT"
	write_env || die "Could not write $ENV_PATH."
	say "Saved to $ENV_PATH."
}

start() {
	step "Starting the station"
	local services="db labs" s gone=""
	case $MODE in linux) services="$services radios" ;; sim) services="$services radios-sim" ;; esac
	services="$services $CHOSEN"
	# Take away what an earlier run started and this one leaves out.
	for s in radios radios-sim "${TOOL_IDS[@]}"; do
		if ! has "$services" "$s" && running "$s"; then gone="$gone $s"; fi
	done
	[ -n "$gone" ] && compose_run rm --stop --force $gone
	compose_run up --detach $services
}

# wait_for SECONDS COMMAND...: tries the command every few seconds until it holds or the time is up.
wait_for() {
	local deadline=$((SECONDS + $1))
	shift
	while :; do
		"$@" && return 0
		[ $SECONDS -ge $deadline ] && return 1
		sleep 3
	done
}

labs_answers() { http_get /api/labs/health >/dev/null; }

# tools_answer reads each tool's status from Labs into STATUS ("id=status" a line)
# and holds when every chosen tool is available.
tools_answer() {
	local body id
	body=$(http_get /api/labs/tools) || return 1
	STATUS=$(printf '%s' "$body" | awk '{ gsub(/[{]"id":"/, "\n") } 1' | awk '
		NR > 1 {
			id = $0; sub(/".*/, "", id); st = ""
			if (match($0, /"status":"[^"]*"/)) st = substr($0, RSTART + 10, RLENGTH - 11)
			print id "=" st
		}')
	for id in $CHOSEN; do
		printf '%s\n' "$STATUS" | grep -qxF "$id=available" || return 1
	done
}

check() {
	step "Checking that everything answers"
	local id failed=""
	if ! wait_for 180 labs_answers; then
		say "Labs and its database do not answer. To see why:"
		say "  docker compose logs --tail 50 labs db"
		die "The station did not start."
	fi
	printf '%-16s %sanswers%s\n' Labs "$GREEN" "$PLAIN"
	STATUS=""
	wait_for 120 tools_answer
	for id in $CHOSEN; do
		if printf '%s\n' "$STATUS" | grep -qxF "$id=available"; then
			printf '%-16s %sanswers%s\n' "$(tool_name "$id")" "$GREEN" "$PLAIN"
		else
			printf '%-16s %sdoes not answer%s\n' "$(tool_name "$id")" "$RED" "$PLAIN"
			failed="$failed $id"
		fi
	done
	if [ -n "$failed" ]; then
		say "To see why:"
		say "  docker compose logs --tail 50$failed"
	fi
}

# set_account gives the account its password in Labs, or checks that it has one.
set_account() {
	step "The account"
	if [ -z "$ACCOUNT_PASSWORD" ]; then
		if compose exec -T labs diphy user list 2>/dev/null | grep -q "^$ACCOUNT "; then
			say "$ACCOUNT keeps its password."
			return
		fi
		say "$ACCOUNT has no password on this station yet."
		new_password
	fi
	printf '%s\n' "$ACCOUNT_PASSWORD" | compose exec -T labs diphy user set "$ACCOUNT" >/dev/null ||
		die "Could not set the password of $ACCOUNT. To try again: docker compose exec labs diphy user set $ACCOUNT"
	good "$ACCOUNT can sign in."
}

finish() {
	step "Ready"
	local ip
	say "Open Diphy Labs at"
	printf '  %s%s%s\n' "$BOLD$CYAN" "http://localhost:$PORT" "$PLAIN"
	for ip in $(lan_addresses); do printf '  %s%s%s\n' "$BOLD$CYAN" "http://$ip:$PORT" "$PLAIN"; done
	if [ -n "$MADE_PASSWORD" ]; then
		say "Sign in as $BOLD$ACCOUNT$PLAIN with the password $BOLD$YELLOW$ACCOUNT_PASSWORD$PLAIN"
		say "It is shown only now. Change it with: docker compose exec labs diphy user set $ACCOUNT"
	else
		say "Sign in as $BOLD$ACCOUNT$PLAIN."
	fi
	say "Then open Radios (press R) and give each radio a tool."
	say "Run ./setup.sh again to change any of these answers."
}

# --- Main --------------------------------------------------------------------

main() {
	DIR="" OPT_MODE="" OPT_LOCATION="" OPT_PASSWORD="" OPT_USER="" OPT_USER_PASSWORD="" OPT_PORT="" OPT_TOOLS="" OPT_RADIO_HOSTS="" OPT_IMAGES="" YES="" NO_BUILD="" IMAGES="" IMAGES_FROM="" PLATFORM=""
	while [ $# -gt 0 ]; do
		local flag=$1 value=""
		case $flag in
		--*=*) value=${flag#*=}; flag=${flag%%=*} ;;
		esac
		case $flag in
		--dir | --mode | --location | --password | --user | --user-password | --port | --tools | --radio-hosts | --images)
			if [ -z "$value" ]; then
				[ $# -ge 2 ] || { usage >&2; exit 2; }
				value=$2
				shift
			fi
			case $flag in
			--dir) DIR=$value ;;
			--mode) OPT_MODE=$value ;;
			--location) OPT_LOCATION=$value ;;
			--password) OPT_PASSWORD=$value ;;
			--user) OPT_USER=$value ;;
			--user-password) OPT_USER_PASSWORD=$value ;;
			--port) OPT_PORT=$value ;;
			--tools) OPT_TOOLS=$value ;;
			--radio-hosts) OPT_RADIO_HOSTS=$value ;;
			--images) OPT_IMAGES=$value ;;
			esac ;;
		--yes | -y) YES=1 ;;
		--no-build) NO_BUILD=1 ;;
		-h | --help) usage; exit 0 ;;
		*) printf 'Unknown option %s\n\n' "$1" >&2; usage >&2; exit 2 ;;
		esac
		shift
	done

	OS=$(uname -s)
	TMP=$(mktemp -d "${TMPDIR:-/tmp}/diphy-setup.XXXXXX") || die "Could not make a temporary folder."
	trap 'stty echo 2>/dev/null; rm -rf "$TMP"' EXIT
	trap 'exit 130' INT TERM

	open_folder
	check_machine
	ask_mode
	ask_images
	check_internet
	get_radios
	find_station_radios
	pick_tools
	ask_location
	ask_password
	ask_account
	ask_port
	summary
	get_images
	start
	check
	set_account
	finish
}

main "$@"
