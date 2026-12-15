#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Checks the exception files in .security/: every Trivy, Semgrep and govulncheck exception says
# why and has a review date no more than a year away, and none has passed its date. Needs yq (v4),
# which GitHub's Ubuntu runners carry.
set -euo pipefail

today=$(date -u +%F)
limit=$(date -u -d '+366 days' +%F 2>/dev/null || date -u -v+366d +%F)
fail=0
err() { echo "::error file=$1::$2"; fail=1; }

f=.security/trivy-ignore.yaml
for kind in vulnerabilities misconfigurations secrets licenses; do
  while IFS='|' read -r id statement expires; do
    [ -n "$id" ] || continue
    [ -n "$statement" ] || err "$f" "$kind $id has no statement (why it is accepted, and by whom)"
    if [ -z "$expires" ]; then
      err "$f" "$kind $id has no expired_at"
    elif [[ "$expires" < "$today" ]]; then
      err "$f" "$kind $id expired on $expires: fix it, or renew it with a fresh justification"
    elif [[ "$expires" > "$limit" ]]; then
      err "$f" "$kind $id expires $expires, more than a year away"
    fi
  done < <(yq -r ".$kind // [] | .[] | (.id // \"\") + \"|\" + ((.statement // \"\") | sub(\"[|\\n]\"; \" \")) + \"|\" + (.expired_at // \"\" | tostring)" "$f")
done

# One exception a line: <id>  <review-by YYYY-MM-DD>  <why, and who accepted it>
# shellcheck disable=SC2094 # err only names the file
dated_list() {
  local f=$1 id expires why
  while read -r id expires why; do
    case "$id" in ''|\#*) continue ;; esac
    if ! [[ "$expires" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}$ ]]; then
      err "$f" "$id needs a review date (YYYY-MM-DD) after it"
    elif [[ "$expires" < "$today" ]]; then
      err "$f" "$id passed its review date $expires: fix it, or renew it with a fresh justification"
    elif [[ "$expires" > "$limit" ]]; then
      err "$f" "$id review date $expires is more than a year away"
    fi
    [ -n "$why" ] || err "$f" "$id has no justification"
  done < "$f"
}
dated_list .security/semgrep-exclude-rules.txt
dated_list .security/govulncheck-ignore

[ "$fail" = 0 ] && echo "Exceptions are justified and dated"
exit "$fail"
