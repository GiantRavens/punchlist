#!/usr/bin/env bash
set -euo pipefail

# bump.sh — prepare a release: everything between "the work is done" and
# "git push". The push is the release (.github/workflows/auto-release.yml
# tags, publishes and bumps the Homebrew tap when VERSION changes on main),
# so this script never pushes and never tags.
#
#   scripts/bump.sh             the version the changelog marks "(unreleased)"
#   scripts/bump.sh patch       1.3.10 -> 1.3.11   (also: minor, major)
#   scripts/bump.sh 1.4.0       exactly that
#
#   --dry-run    say what would change; change nothing, run no tests (it still asks origin about the tag)
#   --no-test    skip the tests and the end-to-end check
#   --commit     commit VERSION and CHANGELOG.md as "Release X.Y.Z"
#
# What it checks before touching a file: the new version is higher than the
# current one, its tag does not exist, CHANGELOG.md has a section for it with
# something in it, the tests and vet pass, and scripts/e2e_collab.py passes
# against a local remote. What it writes: VERSION, and the changelog heading
# without its "(unreleased)" mark, which the release workflow requires.

repo_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_dir"

dry_run=false
no_test=false
commit=false
want=""
for arg in "$@"; do
  case "$arg" in
    --dry-run) dry_run=true ;;
    --no-test) no_test=true ;;
    --commit) commit=true ;;
    -h|--help) sed -n '4,21p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    -*) echo "error: unknown flag $arg" >&2; exit 2 ;;
    *) [[ -z "$want" ]] || { echo "error: one version, not two" >&2; exit 2; }; want="$arg" ;;
  esac
done

die() { echo "error: $*" >&2; exit 1; }

current="$(tr -d '[:space:]' < VERSION)"
[[ "$current" =~ ^([0-9]+)\.([0-9]+)\.([0-9]+)$ ]] || die "VERSION is '$current', not MAJOR.MINOR.PATCH"
major="${BASH_REMATCH[1]}" minor="${BASH_REMATCH[2]}" patch="${BASH_REMATCH[3]}"

case "$want" in
  "")
    marked="$(grep -E '^## [0-9]+\.[0-9]+\.[0-9]+ \(unreleased\)$' CHANGELOG.md | awk '{print $2}' || true)"
    [[ -n "$marked" ]] || die "CHANGELOG.md marks no version '(unreleased)'; say which: patch, minor, major or X.Y.Z"
    [[ "$(wc -l <<<"$marked" | tr -d ' ')" == 1 ]] || die "CHANGELOG.md marks more than one version '(unreleased)'"
    new="$marked" ;;
  patch) new="${major}.${minor}.$((patch + 1))" ;;
  minor) new="${major}.$((minor + 1)).0" ;;
  major) new="$((major + 1)).0.0" ;;
  *) new="$want" ;;
esac
[[ "$new" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "'$new' is not MAJOR.MINOR.PATCH"

# higher than current, compared number by number (1.3.10 follows 1.3.9)
higher="$(printf '%s\n%s\n' "$current" "$new" | sort -t. -k1,1n -k2,2n -k3,3n | tail -1)"
[[ "$new" != "$current" && "$higher" == "$new" ]] || die "$new is not higher than the current $current"

tag="v${new}"
git rev-parse -q --verify "refs/tags/${tag}" >/dev/null && die "tag ${tag} already exists"
# ls-remote --exit-code: 0 the tag is there, 2 it is not, anything else origin did not answer
set +e
git ls-remote --exit-code --tags origin "refs/tags/${tag}" >/dev/null 2>&1
remote_tag=$?
set -e
case "$remote_tag" in
  0) die "tag ${tag} already exists on origin" ;;
  2) ;;
  *) echo "warning: could not ask origin whether ${tag} exists (offline, or no origin); the release workflow skips a version that is already tagged" >&2 ;;
esac

# the changelog section: "## X.Y.Z" or "## X.Y.Z (unreleased)", with a body
heading="$(grep -E "^## ${new//./\\.}( \(unreleased\))?$" CHANGELOG.md || true)"
if [[ -z "$heading" ]]; then
  near="$(grep -nE "^##[[:space:]]+${new//./\\.}([^0-9.]|$)" CHANGELOG.md | head -1 || true)"
  [[ -z "$near" ]] || die "CHANGELOG.md line ${near%%:*} looks like the ${new} heading but is not exactly '## ${new}' or '## ${new} (unreleased)' (trailing spaces, or Windows line ends?)"
  die "CHANGELOG.md has no '## ${new}' section; write it first (it becomes the release notes)"
fi
[[ "$(wc -l <<<"$heading" | tr -d ' ')" == 1 ]] || die "CHANGELOG.md has more than one section for ${new}"
body_lines="$(awk -v h="$heading" '$0==h{f=1;next} /^## /{f=0} f && NF && !/^#/' CHANGELOG.md | wc -l | tr -d ' ')"
[[ "$body_lines" -gt 0 ]] || die "the '${heading}' section of CHANGELOG.md is empty"
others="$(grep -E '^## [0-9]+\.[0-9]+\.[0-9]+ \(unreleased\)$' CHANGELOG.md | grep -vxF "$heading" || true)"
[[ -z "$others" ]] || die "CHANGELOG.md still marks another version unreleased: ${others}"

dirty="$(git status --porcelain)"
if $commit && [[ -n "$dirty" ]]; then
  die "--commit needs a clean working tree, so the release commit holds the bump and nothing else"
fi

branch="$(git branch --show-current)"
[[ -n "$branch" ]] || branch="a detached HEAD"
echo "punchlist ${current} -> ${new}"
echo "  VERSION        ${current} -> ${new}"
if [[ "$heading" != "## ${new}" ]]; then
  echo "  CHANGELOG.md   '${heading}' -> '## ${new}'"
else
  echo "  CHANGELOG.md   '## ${new}' (${body_lines} lines of notes)"
fi
$no_test || echo "  checks         go test ./..., go vet ./..., scripts/e2e_collab.py"
$commit && echo "  commit         Release ${new}"

if $dry_run; then
  echo "dry run: nothing changed."
  exit 0
fi

if ! $no_test; then
  echo "running tests..."
  go test ./... >/dev/null || die "tests fail; nothing changed"
  go vet ./... || die "go vet fails; nothing changed"
  echo "running the end-to-end check..."
  python3 scripts/e2e_collab.py >/dev/null || die "scripts/e2e_collab.py fails (run it to see); nothing changed"
fi

# the changelog first, checked, then VERSION: a failure leaves VERSION alone
if [[ "$heading" != "## ${new}" ]]; then
  HEADING="$heading" NEW="## ${new}" perl -pi -e 'chomp(my $l = $_); $_ = "$ENV{NEW}\n" if $l eq $ENV{HEADING}' CHANGELOG.md
fi
grep -qx "## ${new}" CHANGELOG.md || die "CHANGELOG.md did not take the '## ${new}' heading; VERSION is unchanged"
printf '%s\n' "$new" > VERSION

if $commit; then
  git add VERSION CHANGELOG.md
  git commit -q -m "Release ${new}"
  echo "committed: $(git log --oneline -1)"
else
  echo "written. Commit VERSION and CHANGELOG.md when you are ready."
fi

echo
if [[ "$branch" == "main" ]]; then
  echo "To release: git push origin main"
else
  echo "You are on ${branch}. The release happens when this reaches main with VERSION changed:"
  echo "  merge it into main, then git push origin main"
fi
echo "Then watch it: gh run watch \$(gh run list -w auto-release -L 1 --json databaseId -q '.[0].databaseId')"
