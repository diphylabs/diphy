#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Checks that every commit a pull request adds is signed off under the Developer Certificate of
# Origin (see CONTRIBUTING.md): a "Signed-off-by:" trailer with the commit author's name and
# email, as `git commit -s` writes it. Merge commits are left out, and so are Dependabot's pull
# requests: PR_AUTHOR is the login GitHub gives for who opened the pull request, which a
# contributor can't set, unlike a commit's author name or email.
# Pull requests only: tags and the weekly run check nothing here.
set -euo pipefail

if [ "${EVENT:-}" != pull_request ]; then
  echo "dco: not a pull request, nothing to check"
  exit 0
fi
if [ "${PR_AUTHOR:-}" = "dependabot[bot]" ]; then
  echo "dco: opened by Dependabot, nothing to check"
  exit 0
fi

bad=0
n=0
while read -r sha; do
  n=$((n + 1))
  author="$(git log -1 --format='%an <%ae>' "$sha")"
  if ! git log -1 --format='%(trailers:key=Signed-off-by,valueonly,unfold)' "$sha" \
      | sed 's/[[:space:]]*$//' | grep -qixF -- "$author"; then
    echo "::error title=DCO::$(git log -1 --format='%h %s' "$sha") has no \"Signed-off-by: $author\""
    bad=1
  fi
done < <(git rev-list --no-merges "${PR_BASE}..${PR_HEAD}")

if [ "$bad" -ne 0 ]; then
  cat <<'MSG'
Some commits are not signed off. Sign them off and push again:
  git rebase --signoff origin/main
  git push --force-with-lease
To sign off from now on, commit with `git commit -s`. See CONTRIBUTING.md.
MSG
  exit 1
fi
echo "dco: $n commit(s), all signed off"
