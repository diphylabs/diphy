#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# govulncheck over the Go code, with the Go toolchain on the PATH (the one the images are built
# with, in CI). It follows the call graph, so it fails only on a vulnerability the code can reach,
# in a module or in the standard library of that Go, once a fixed version exists; one with no fix
# yet is listed as a warning, like TRIVY_IGNORE_UNFIXED. The Go vulnerability database gives no
# severity, so every reachable one counts.
# Exceptions: .security/govulncheck-ignore (GO-YYYY-NNNN, review date, why).
# Writes reports/govulncheck.json. Needs jq.
set -euo pipefail

version=${GOVULNCHECK_VERSION:-v1.11.0}
ignore=.security/govulncheck-ignore

bin=$(go env GOBIN)
bin=${bin:-$(go env GOPATH)/bin}/govulncheck
if ! [ -x "$bin" ] || ! grep -qF "govulncheck@$version" <<< "$("$bin" -version 2> /dev/null)"; then
  go install "golang.org/x/vuln/cmd/govulncheck@$version"
fi

mkdir -p reports
"$bin" -format json ./... > reports/govulncheck.json

# Reachable: a finding whose trace starts at a function (module and package-level findings
# have none). One line per vulnerability: id, module, found in, fixed in.
mapfile -t found < <(jq -r '
  select(.finding and .finding.trace[0].function)
  | [.finding.osv, .finding.trace[0].module, (.finding.trace[0].version // "-"), (.finding.fixed_version // "")]
  | @tsv' reports/govulncheck.json | sort -u)

declare -A ignored=()
if [ -f "$ignore" ]; then
  while read -r id _; do
    case "$id" in ''|\#*) continue ;; esac
    ignored[$id]=1
  done < "$ignore"
fi

status=0
for line in "${found[@]+"${found[@]}"}"; do
  IFS=$'\t' read -r id module have fixed <<< "$line"
  summary=$(jq -r --arg id "$id" 'select(.osv.id == $id) | .osv.summary // ""' reports/govulncheck.json | head -1)
  where="$module $have"
  if [ -n "${ignored[$id]:-}" ]; then
    echo "ignored $id ($where): see $ignore"
  elif [ -z "$fixed" ]; then
    echo "::warning title=govulncheck $id::$where, no fixed version yet: $summary (https://pkg.go.dev/vuln/$id)"
  else
    echo "::error title=govulncheck $id::$where, fixed in $fixed: $summary (https://pkg.go.dev/vuln/$id)"
    status=1
  fi
done

if [ "$status" = 0 ]; then
  echo "govulncheck: no reachable vulnerability with a fix (${#found[@]} reachable in all)"
else
  echo "::error title=govulncheck::The code reaches the vulnerabilities above. Upgrade the module (go get <module>@<fixed>) or Go (the Dockerfile's golang stages), or record a dated exception in $ignore"
fi
exit "$status"
