#!/bin/bash
# SD2NAS OneDrive script (README.md "OneDrive camera roll").
#
# Run it nightly from User Scripts. It downloads the photos the OneDrive camera
# roll got in the last ONEDRIVE_MAX_AGE with rclone, then imports the landing
# folder through SD2NAS like a card that is never formatted, and sends the
# result as an Unraid notification. It never deletes anything from OneDrive:
# it only runs rclone copy, and the README's read-only scopes make Microsoft
# refuse deletes anyway.
#
#   bash /boot/config/plugins/unassigned.devices/sd2nas-onedrive.sh [--dry-run]
#
# --dry-run (or ONEDRIVE_DRY_RUN=1) prints what it would download and import
# and changes nothing.
#
# Settings go in sd2nas.cfg (SD2NAS_CONF), the card script's file, so updating
# this script keeps them. SD2NAS_URL and SD2NAS_TOKEN as for the card script,
# and any of these to change the defaults below:
#   ONEDRIVE_REMOTE='onedrive:Pictures/Camera Roll'      # rclone remote:path
#   ONEDRIVE_LANDING=/mnt/user/photos/Management/OneDrive # host folder rclone copies into
#   ONEDRIVE_MAX_AGE=30d        # download only files newer than this (rclone --max-age)
#   ONEDRIVE_CARD=/cards/onedrive # the landing folder inside the container
#   ONEDRIVE_LABEL=OneDrive     # the "card" name in SD2NAS and the notifications
#   ONEDRIVE_STALE_DAYS=7       # alert when no run has fully succeeded for this long
#   ONEDRIVE_TRIM_DAYS=35       # see trim_landing; must stay above ONEDRIVE_MAX_AGE

SD2NAS_CONF="${SD2NAS_CONF:-/boot/config/plugins/unassigned.devices/sd2nas.cfg}"
conf_rc=0
if [ -r "$SD2NAS_CONF" ]; then
	# shellcheck source=/dev/null
	. "$SD2NAS_CONF"
	conf_rc=$? # bash stops at a bad line (such as a literal <port>) and returns 2
fi
for v in SD2NAS_URL SD2NAS_TOKEN SD2NAS_NOTIFY SD2NAS_MAX_TIME ONEDRIVE_REMOTE ONEDRIVE_LANDING \
	ONEDRIVE_MAX_AGE ONEDRIVE_CARD ONEDRIVE_LABEL ONEDRIVE_STALE_DAYS ONEDRIVE_TRIM_DAYS ONEDRIVE_STATE; do
	# A cfg saved with Windows line endings leaves a CR on every value.
	printf -v "$v" '%s' "${!v%$'\r'}"
done
SD2NAS_URL="${SD2NAS_URL:-http://localhost:8080}"
SD2NAS_TOKEN="${SD2NAS_TOKEN:-}"
SD2NAS_NOTIFY="${SD2NAS_NOTIFY:-/usr/local/emhttp/webGui/scripts/notify}"
SD2NAS_MAX_TIME="${SD2NAS_MAX_TIME:-7260}" # SD2NAS answers by itself after 2 hours
ONEDRIVE_REMOTE="${ONEDRIVE_REMOTE:-onedrive:Pictures/Camera Roll}"
ONEDRIVE_LANDING="${ONEDRIVE_LANDING:-/mnt/user/photos/Management/OneDrive}"
ONEDRIVE_MAX_AGE="${ONEDRIVE_MAX_AGE:-30d}"
ONEDRIVE_CARD="${ONEDRIVE_CARD:-/cards/onedrive}"
ONEDRIVE_LABEL="${ONEDRIVE_LABEL:-OneDrive}"
ONEDRIVE_STALE_DAYS="${ONEDRIVE_STALE_DAYS:-7}"
ONEDRIVE_TRIM_DAYS="${ONEDRIVE_TRIM_DAYS:-35}"
ONEDRIVE_STATE="${ONEDRIVE_STATE:-${SD2NAS_CONF%/*}/onedrive.last-ok}" # touched after each fully successful run
PATH="$PATH:/usr/local/sbin:/usr/sbin:/sbin:/usr/bin:/bin"

DRY_RUN="${ONEDRIVE_DRY_RUN:-}"
[ "$1" = "--dry-run" ] && DRY_RUN=1
[ "$DRY_RUN" = 0 ] && DRY_RUN=""

# log TEXT: a syslog line (stderr if logger fails), and a line on stdout for
# the User Scripts log.
log() {
	printf 'sd2nas-onedrive: %s\n' "$1"
	logger -t sd2nas -- "onedrive: $1" 2>/dev/null || printf 'sd2nas: onedrive: %s\n' "$1" >&2
}

if [ "$conf_rc" -ne 0 ]; then
	log "$SD2NAS_CONF has an error, so settings from that line on were ignored; using SD2NAS_URL=$SD2NAS_URL"
fi

# notify LEVEL TEXT: an Unraid notification, plus a syslog line. A dry run
# only prints it.
notify() {
	if [ -n "$DRY_RUN" ]; then
		log "dry run, would notify $1: $2"
		return
	fi
	log "$1: $2"
	if ! "$SD2NAS_NOTIFY" -e "SD2NAS" -s "SD2NAS" -d "$2" -i "$1" </dev/null; then
		log "the notification above could not be sent"
	fi
}

# json_string TEXT: TEXT as a JSON string; control characters become spaces.
json_string() {
	local bs='\' q='"' s=$1
	s=${s//"$bs"/"$bs$bs"}
	s=${s//"$q"/"$bs$q"}
	s=${s//[[:cntrl:]]/ }
	printf '"%s"' "$s"
}

# post PATH MAX_TIME DATA: POST to SD2NAS. Sets CODE (the HTTP status, 000
# without a reply) and BODY; returns curl's exit status.
post() {
	local tmp rc auth=()
	CODE=000
	BODY=""
	if ! tmp=$(mktemp); then
		log "could not create a temporary file for the request to SD2NAS"
		return 1
	fi
	if [ -n "$SD2NAS_TOKEN" ]; then
		auth=(-H "Authorization: Bearer $SD2NAS_TOKEN")
	fi
	CODE=$(curl -q -sS --connect-timeout 10 --max-time "$2" -o "$tmp" -w '%{http_code}' \
		-X POST -H "X-SD2NAS: 1" -H "Content-Type: application/json" "${auth[@]}" \
		--data-binary "$3" "$SD2NAS_URL$1")
	rc=$?
	BODY=$(<"$tmp")
	rm -f "$tmp"
	return "$rc"
}

# server_reply: true when BODY is SD2NAS's two lines, a level and a message;
# sets LEVEL and MSG.
server_reply() {
	LEVEL=$(printf '%s\n' "$BODY" | sed -n 1p)
	MSG=$(printf '%s\n' "$BODY" | sed -n 2p)
	case "$LEVEL" in
		normal | warning | alert) [ -n "$MSG" ] ;;
		*) return 1 ;;
	esac
}

# not_a_card TEXT: TEXT without SD2NAS's advice about formatting or
# unmounting the card, which means nothing for OneDrive.
not_a_card() {
	local s=$1
	s=${s//" Card safe to format."/}
	s=${s//" Do not format the card."/}
	s=${s//" Card left mounted."/}
	printf '%s' "$s"
}

# pull: copy the photos newer than ONEDRIVE_MAX_AGE from OneDrive into the
# landing folder. Files already there are skipped, so each downloads once.
# Returns rclone's exit status; on failure sets PULL_ERR to its last line,
# and PULL_AUTH=1 when its output says the sign-in has lapsed.
pull() {
	local out rc dry=()
	PULL_ERR=""
	PULL_AUTH=""
	[ -n "$DRY_RUN" ] && dry=(--dry-run)
	if ! out=$(mktemp); then
		log "could not create a temporary file for rclone's output"
		PULL_ERR="could not create a temporary file"
		return 1
	fi
	log "copying $ONEDRIVE_REMOTE to $ONEDRIVE_LANDING (files newer than $ONEDRIVE_MAX_AGE)"
	rclone copy "$ONEDRIVE_REMOTE" "$ONEDRIVE_LANDING" --max-age "$ONEDRIVE_MAX_AGE" \
		--log-level NOTICE "${dry[@]}" </dev/null >"$out" 2>&1
	rc=$?
	while IFS= read -r line; do
		[ -n "$line" ] && log "rclone: $line"
	done <"$out"
	if [ "$rc" -ne 0 ]; then
		PULL_ERR=$(grep -v '^[[:space:]]*$' "$out" | tail -n 1)
		PULL_ERR="${PULL_ERR//[[:cntrl:]]/ }"
		grep -qiE "couldn't fetch token|invalid_grant|unauthenticated|InvalidAuthenticationToken|token expired" "$out" && PULL_AUTH=1
	fi
	rm -f "$out"
	return "$rc"
}

# pull_failed RC: alert that rclone failed. An expired or revoked sign-in
# gets the command that renews it.
pull_failed() {
	local msg="$ONEDRIVE_LABEL: rclone failed (exit $1), so new photos may not have been downloaded."
	if [ -n "$PULL_AUTH" ]; then
		msg="$msg The OneDrive sign-in has expired or was revoked: run rclone config reconnect ${ONEDRIVE_REMOTE%%:*}: in the Unraid terminal."
	fi
	[ -n "$PULL_ERR" ] && msg="$msg rclone said: $PULL_ERR"
	notify alert "$msg"
}

# ingest: import the landing folder. Returns 0 when SD2NAS answered 200 (the
# import finished), and passes SD2NAS's message on.
ingest() {
	local rc
	if [ -n "$DRY_RUN" ]; then
		local n
		n=$(find "$ONEDRIVE_LANDING" -type f 2>/dev/null | wc -l)
		log "dry run, would import $ONEDRIVE_CARD as $ONEDRIVE_LABEL (files in $ONEDRIVE_LANDING now: $((n)); SD2NAS skips the ones it knows)"
		return 0
	fi
	post "/api/ingest?wait=1&format=text" "$SD2NAS_MAX_TIME" \
		"{\"path\":$(json_string "$ONEDRIVE_CARD"),\"label\":$(json_string "$ONEDRIVE_LABEL"),\"uuid\":\"\"}"
	rc=$?
	if [ "$rc" -ne 0 ]; then
		log "import of $ONEDRIVE_LABEL failed: curl exit $rc"
	fi
	if [ "$rc" -eq 28 ]; then
		notify alert "$ONEDRIVE_LABEL: SD2NAS did not finish importing in time. Check SD2NAS."
		return 1
	elif [ "$rc" -ne 0 ]; then
		notify alert "$ONEDRIVE_LABEL: SD2NAS did not answer, so nothing was imported. Is the container running?"
		return 1
	elif ! server_reply; then
		notify alert "$ONEDRIVE_LABEL: SD2NAS could not import $ONEDRIVE_CARD (HTTP $CODE). Check SD2NAS."
		return 1
	fi
	MSG=$(not_a_card "$MSG")
	case "$MSG" in
		"$ONEDRIVE_LABEL: "*) ;;
		*) MSG="$ONEDRIVE_LABEL: $MSG" ;; # a refused request names no card
	esac
	notify "$LEVEL" "$MSG"
	[ "$CODE" = 200 ]
}

# trim_landing: delete local copies older than ONEDRIVE_TRIM_DAYS from the
# landing folder, and nothing else; OneDrive keeps its copies. Off for now:
# uncomment the call below to turn it on. It runs only after a fully
# successful run, so a night SD2NAS missed never trims photos rclone won't
# download again. ONEDRIVE_TRIM_DAYS must stay above ONEDRIVE_MAX_AGE, or
# rclone downloads the trimmed files again.
trim_landing() {
	local days=$ONEDRIVE_TRIM_DAYS
	case "$days" in
		'' | *[!0-9]*)
			log "ONEDRIVE_TRIM_DAYS=$days is not a number of days, so nothing was trimmed"
			return
			;;
	esac
	if [ ! -d "$ONEDRIVE_LANDING" ] || [ "$ONEDRIVE_LANDING" = / ]; then
		log "landing folder $ONEDRIVE_LANDING is missing, so nothing was trimmed"
		return
	fi
	if [ -n "$DRY_RUN" ]; then
		find "$ONEDRIVE_LANDING" -type f -mtime "+$days" -print | while IFS= read -r f; do
			log "dry run, would trim $f"
		done
		return
	fi
	find "$ONEDRIVE_LANDING" -type f -mtime "+$days" -print -delete | while IFS= read -r f; do
		log "trimmed $f"
	done
}

# check_stale: alert when the last fully successful run is more than
# ONEDRIVE_STALE_DAYS old: photos older than ONEDRIVE_MAX_AGE are never
# downloaded, so a long outage loses them. A missing stamp starts the clock.
check_stale() {
	local last now days
	case "$ONEDRIVE_STALE_DAYS" in
		'' | *[!0-9]*) return ;;
	esac
	if ! last=$(stat -c %Y "$ONEDRIVE_STATE" 2>/dev/null); then
		[ -z "$DRY_RUN" ] && { touch "$ONEDRIVE_STATE" || log "could not create $ONEDRIVE_STATE"; }
		return
	fi
	now=$(date +%s)
	days=$(((now - last) / 86400))
	if [ "$days" -gt "$ONEDRIVE_STALE_DAYS" ]; then
		notify alert "$ONEDRIVE_LABEL: no import has fully succeeded for $days days. Photos older than $ONEDRIVE_MAX_AGE are not downloaded, so fix this before they fall out of the window."
	fi
}

ok=1
pull
rc=$?
if [ "$rc" -ne 0 ]; then
	ok=0
	pull_failed "$rc"
fi
# Import even after a failed pull: whatever did land is worth importing.
ingest || ok=0
# [ "$ok" = 1 ] && trim_landing # uncomment to delete local copies older than ONEDRIVE_TRIM_DAYS
if [ "$ok" = 1 ] && [ -z "$DRY_RUN" ]; then
	touch "$ONEDRIVE_STATE" || log "could not update $ONEDRIVE_STATE"
else
	check_stale
fi
exit 0
