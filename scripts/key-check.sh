#!/usr/bin/env bash
# Looks for keys and passwords in commits, with the rules of gitleaks:
#   scripts/key-check.sh <base>..HEAD   the commits since <base>
#   scripts/key-check.sh                the whole history of all branches and tags
# The log of the workflow is public: it shows the kind of a find and the object in git, never the
# value and no file name, because a name can hold a key too.
#
# gitleaks gets the content of each new object and no difference, which leaves out merges, binary files
# and what a .gitattributes hides. It gets no names either: it takes .env.branch for an archive (.br).
# Its rule for a Kubernetes Secret needs the ending .yaml, so each content has it.
set -euo pipefail

version=8.30.1
sha256=551f6fc83ea457d62a0d98237cbad105af8d557003051f41f3e7ca7b3f2470eb # gitleaks_<version>_linux_x64.tar.gz

[ $# -gt 0 ] || set -- --all
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
curl -fsSL --retry 3 -o "$work/gitleaks.tar.gz" "https://github.com/gitleaks/gitleaks/releases/download/v$version/gitleaks_${version}_linux_x64.tar.gz"
echo "$sha256  $work/gitleaks.tar.gz" | sha256sum --check --quiet
tar -xzf "$work/gitleaks.tar.gz" -C "$work" gitleaks

# put <name>: standard input becomes something to read for gitleaks.
# - Without the zeros UTF-16 can be read.
# - Pieces, because gitleaks cuts at about 100 KB. Twice, so that a key at an edge is whole in the other one.
# - An empty line first, because gitleaks skips what begins like a program, and "MZ" is enough for that.
put() {
  mkdir "$work/new/$1"
  tr -d '\000' > "$work/one"
  for start in 1 45001; do
    tail -c "+$start" "$work/one" | split -b 90000 --filter='{ echo; cat; } > "$FILE.yaml"' - "$work/new/$1/$start"
  done
}

# The rules of gitleaks, and two for keys of this project that they miss
cat > "$work/rules.toml" <<'EOF'
[extend]
useDefault = true
[[rules]]
id = "tmdb-api-key"
regex = '''(?is)tmdb.{0,40}?\b([0-9a-f]{32})\b'''
[[rules]]
id = "certificate-or-key-as-base64"
regex = '''\bMII[A-Za-z0-9+/]{200,}'''
EOF

mkdir "$work/new"
git rev-list --objects "$@" | git cat-file --batch-check='%(objecttype) %(objectname) %(rest)' | sed '/^tree /d' > "$work/objects"
while read -r type id _; do
  git cat-file "$type" "$id" | put "$id"
done < "$work/objects"
cut -d ' ' -f 3- "$work/objects" | put names
# A made-up key that has to be found, or the scanner saw nothing
echo "ghp_$(head -c 999 /dev/urandom | base64 -w 0 | tr -dc 'a-zA-Z0-9' | cut -c 1-36)" | put canary

echo "Read: $(grep -c '^commit ' "$work/objects" || true) commits, $(grep -c '^blob ' "$work/objects" || true) new files"
# A .gitleaks.toml or .gitleaksignore of a commit has no effect here
cd "$work/new"
"$work/gitleaks" dir . --config "$work/rules.toml" --redact --no-banner --log-level error \
  --ignore-gitleaks-allow --exit-code 0 --report-format json --report-path "$work/finds.json"
# go.sum holds checksums, and the rule for unknown kinds takes some of them for keys
sed -n -E 's/^blob ([0-9a-f]+) (.*\/)?go\.sum$/\1 generic-api-key/p' "$work/objects" > "$work/checksums"
{
  jq -r '.[] | (.File | split("/")[0]) + " " + .RuleID' "$work/finds.json"
  sed -n -E 's/^blob ([0-9a-f]+) .*\.(p12|pfx|p8|jks|keystore)$/\1 key-file/Ip' "$work/objects"
} | sort -u | { grep -v -x -F -f "$work/checksums" || true; } > "$work/finds"
grep -q '^canary ' "$work/finds" || { echo "The scanner did not find the made-up key: nothing is proven."; exit 2; }
sed -i '/^canary /d' "$work/finds"

[ -s "$work/finds" ] || { echo "No key found."; exit 0; }
while read -r id rule; do
  case $(sed -n "s/^\([a-z]*\) $id .*/\1/p" "$work/objects") in
    blob) echo "FOUND $rule in the file of: git log --all -m --name-only --oneline --find-object=$id" ;;
    '') echo "FOUND $rule in the name of a file" ;;
    *) echo "FOUND $rule in the message of: git show $id" ;;
  esac
done < "$work/finds"
echo "End these keys at their providers first: they are in the history already."
exit 1
