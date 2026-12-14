# Each line changes the code in one place. The tests must fail for each of them.
P="internal/stackql/$(cat ci-check/package)"
bad=0; n=0
while IFS= read -r line; do
  [ -z "$line" ] && continue
  file=${line%% *}; expr=${line#* }; n=$((n+1))
  cp "$P/$file" /tmp/backup.go
  perl -0pi -e "$expr" "$P/$file"
  if cmp -s "$P/$file" /tmp/backup.go; then echo "NO CHANGE: $line"; bad=1
  elif ! go build "./$P" 2>/tmp/build.txt; then echo "DOES NOT BUILD: $line"; cat /tmp/build.txt; bad=1
  elif go test -count=1 "./$P" > /tmp/out.txt 2>&1; then echo "SURVIVED: $line"; bad=1
  else echo "found: $line -> $(grep -m1 -- '--- FAIL' /tmp/out.txt || grep -m1 panic /tmp/out.txt)"; fi
  cp /tmp/backup.go "$P/$file"
done < ci-check/mutations.txt
echo "$n changes"; exit $bad
