#!/usr/bin/env bash
# Read-only release gate. Upload to an immutable version directory before running.
set -euo pipefail
if [[ $# != 3 ]]; then
  echo "Usage: bash verify-agent-release.sh RELEASE_DIRECTORY HTTPS_VERSION_URL CA_BUNDLE" >&2
  exit 2
fi
release_dir=$1
release_url=${2%/}
ca_bundle=$3
[[ -d "$release_dir" && -f "$ca_bundle" && "$release_url" == https://* ]] || exit 2
for tool in jq curl shasum osslsigncode; do command -v "$tool" >/dev/null; done
manifest="$release_dir/manifest.json"
jq -e '
 (.version | test("^[0-9]+\\.[0-9]+\\.[0-9]+(-qdt[0-9]+)?$")) and
 (.artifacts | length > 0 and length <= 1000) and
 (all(.artifacts[]; (.file | test("^[A-Za-z0-9][A-Za-z0-9._-]*$")) and (.sha256 | test("^[a-fA-F0-9]{64}$")))) and
 (([.artifacts[].file] | length) == ([.artifacts[].file] | unique | length))
' "$manifest" >/dev/null
version=$(jq -r '.version' "$manifest")
jq -e --arg version "$version" '
  all(.artifacts[];
    .file as $file |
    if ($file | test("^(qdt-rmm-agent-|tacticalagent-v).*windows-.*\\.exe$")) then
      any(["amd64", "386"][];
        $file == ("qdt-rmm-agent-" + $version + "-windows-" + . + ".exe") or
        $file == ("tacticalagent-v" + $version + "-windows-" + . + ".exe"))
    else true end)
' "$manifest" >/dev/null || { echo "Invalid Windows RMM artifact name or version" >&2; exit 1; }
[[ "$release_url" == */"$version" ]] || { echo "URL must end in the immutable release version" >&2; exit 1; }
# The public manifest must describe exactly the locally verified release.
local_manifest=$(jq -Sc . "$manifest")
remote_manifest=$(curl --fail --silent --show-error --proto '=https' --max-time 20 "$release_url/manifest.json" | jq -Sc .)
[[ "$local_manifest" == "$remote_manifest" ]] || { echo "Public manifest differs" >&2; exit 1; }
while IFS=$'\t' read -r file expected; do
  artifact="$release_dir/$file"
  [[ -f "$artifact" && ! -L "$artifact" ]] || { echo "Missing regular file: $file" >&2; exit 1; }
  actual=$(shasum -a 256 "$artifact")
  [[ "${actual%% *}" == "$expected" ]] || { echo "Checksum mismatch: $file" >&2; exit 1; }
  if [[ "$file" == *.exe ]]; then
    osslsigncode verify -CAfile "$ca_bundle" -in "$artifact" >/dev/null
  fi
  downloaded=$(curl --fail --silent --show-error --proto '=https' --max-time 180 "$release_url/$file" | shasum -a 256)
  [[ "${downloaded%% *}" == "$expected" ]] || { echo "Public download mismatch: $file" >&2; exit 1; }
  printf 'Verified: %s\n' "$file"
done < <(jq -r '.artifacts[] | [.file,(.sha256 | ascii_downcase)] | @tsv' "$manifest")

# A Windows update must install exactly the executable offered for enrollment.
extract_root=""
trap 'if [[ -n "$extract_root" ]]; then rm -rf -- "$extract_root"; fi' EXIT
for arch in amd64 386; do
  client="qdt-rmm-agent-$version-windows-$arch.exe"
  update="tacticalagent-v$version-windows-$arch.exe"
  client_hash=$(jq -r --arg file "$client" '.artifacts[] | select(.file == $file) | .sha256 | ascii_downcase' "$manifest")
  update_hash=$(jq -r --arg file "$update" '.artifacts[] | select(.file == $file) | .sha256 | ascii_downcase' "$manifest")
  if [[ -z "$client_hash" && -z "$update_hash" ]]; then continue; fi
  [[ -n "$client_hash" && -n "$update_hash" ]] || { echo "Windows $arch requires both install and update artifacts" >&2; exit 1; }
  jq -e --arg update "$update" --arg client "$client" --arg hash "$client_hash" '
    .artifacts[] | select(.file == $update) |
    if has("payload_file") or has("payload_sha256") then
      .payload_file == $client and (.payload_sha256 | ascii_downcase) == $hash
    else true end
  ' "$manifest" >/dev/null || { echo "Invalid update payload metadata: $update" >&2; exit 1; }
  command -v innoextract >/dev/null
  if [[ -z "$extract_root" ]]; then extract_root=$(mktemp -d); fi
  innoextract --test --extract --silent --output-dir "$extract_root/$arch" "$release_dir/$update"
  payload="$extract_root/$arch/app/tacticalrmm.exe"
  [[ -f "$payload" && ! -L "$payload" ]] || { echo "Missing regular client payload: $update" >&2; exit 1; }
  payload_hash=$(shasum -a 256 "$payload")
  [[ "${payload_hash%% *}" == "$client_hash" ]] || { echo "Update contains a different client: $update" >&2; exit 1; }
  printf 'Verified identical install/update client: windows/%s\n' "$arch"
done
printf 'Release %s verified. No configuration was changed.\n' "$version"
