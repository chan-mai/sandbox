#!/usr/bin/env bash
# タグから到達できないmanifestの削除
# 必須: IMAGE_REPO, PACKAGE_OWNER, GH_TOKEN, 任意: DRY_RUN=1
set -euo pipefail

package=${IMAGE_REPO##*/}
api="/users/$PACKAGE_OWNER/packages/container/$package/versions"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# 初回リリース前
if ! err=$(gh api "/users/$PACKAGE_OWNER/packages/container/$package" 2>&1 >/dev/null); then
	if [[ $err == *"HTTP 404"* ]]; then
		echo "::notice::package $package not found, skipping"
		exit 0
	fi
	echo "$err" >&2
	exit 1
fi

gh api --paginate "$api?per_page=100" \
	--jq '.[] | [.id, .name, (.metadata.container.tags | join(","))] | @tsv' >"$work/versions"

referrer_tag() { [[ $1 =~ ^sha256-[0-9a-f]{64}$ ]]; }

keep() {
	echo "$1" >>"$work/keep"
	oras manifest fetch "$IMAGE_REPO@$1" | jq -r '.manifests[]?.digest' >>"$work/keep"
}

: >"$work/keep"
# バージョンタグのインデックスと各プラットフォームのmanifest
while IFS=$'\t' read -r _ digest tags; do
	for tag in ${tags//,/ }; do
		if ! referrer_tag "$tag"; then
			keep "$digest"
			break
		fi
	done
done <"$work/versions"
if [[ ! -s $work/keep ]]; then
	echo "no version tag found, refusing to prune" >&2
	exit 1
fi

# 保持対象manifestのattestation
while IFS=$'\t' read -r _ digest tags; do
	for tag in ${tags//,/ }; do
		if referrer_tag "$tag" && grep -qx "sha256:${tag#sha256-}" "$work/keep"; then
			keep "$digest"
			break
		fi
	done
done <"$work/versions"

while IFS=$'\t' read -r id digest tags; do
	if grep -qx "$digest" "$work/keep"; then
		continue
	fi
	echo "delete $digest ${tags:-(untagged)}"
	if [[ ${DRY_RUN:-} != 1 ]] && ! gh api -X DELETE "$api/$id" >/dev/null; then
		echo "::warning::failed to delete $digest"
	fi
done <"$work/versions"
