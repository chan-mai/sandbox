// RELEASE_PLAN=1はdry-runでのバージョン決定用
const plan = process.env.RELEASE_PLAN === '1';
const preset = { preset: 'conventionalcommits' };

export default {
	branches: ['develop'],
	plugins: plan
		? [
				['@semantic-release/commit-analyzer', preset],
				['@semantic-release/exec', { verifyReleaseCmd: 'echo "version=${nextRelease.version}" >> "$GITHUB_OUTPUT"' }],
			]
		: [
				['@semantic-release/commit-analyzer', preset],
				['@semantic-release/release-notes-generator', preset],
				[
					'@semantic-release/exec',
					{
						// ビルド済み成果物とのバージョン不一致防止
						verifyReleaseCmd: 'test "${nextRelease.version}" = "$RELEASE_VERSION"',
						publishCmd: [
							'oras manifest index create "$IMAGE_REPO:${nextRelease.version},latest" $(cat image-digests/*) --annotation "org.opencontainers.image.source=$IMAGE_SOURCE"',
							'for n in gateway web; do oras manifest index create "ghcr.io/chan-mai/sandbox-$n:${nextRelease.version},latest" $(cat container-digests/$n/*) --annotation "org.opencontainers.image.source=$IMAGE_SOURCE" || exit 1; done',
						].join(' && '),
					},
				],
				['@semantic-release/npm', { pkgRoot: 'sdk/typescript' }],
				['@semantic-release/github', { assets: [{ path: 'dist/*' }] }],
			],
};
