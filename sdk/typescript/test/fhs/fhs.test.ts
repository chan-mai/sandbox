import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { Client, Sandbox } from '../../src/index.js';

// 要SANDBOX_API_URL, SANDBOX_API_TOKEN, ゲストからのインターネット接続
const client = new Client();
let sandbox: Sandbox;
let arch: string;
const cleanup: Array<() => Promise<unknown>> = [];

const run = async (command: string) => {
	const r = await sandbox.exec(command, { cwd: '/tmp', timeout: 600_000 });
	if (r.exitCode !== 0) throw new Error(`exit ${r.exitCode}: ${command}\n${r.stdout}${r.stderr}`);
	return r.stdout;
};

beforeAll(async () => {
	// 外部からの取得のため全宛先を許可
	sandbox = await Sandbox.create({ client, egress: { rules: [{ host: '*' }] } });
	cleanup.push(() => sandbox.delete());
	arch = (await run('uname -m')).trim();
}, 180_000);

afterAll(async () => {
	for (const fn of cleanup) await fn();
});

describe('FHSを前提とするソフトウェア', { timeout: 600_000 }, () => {
	it('FHSのパスのshebangでbash, python3, perl, nodeのスクリプトを実行', async () => {
		const scripts = {
			'/bin/bash': 'echo bash',
			'/usr/bin/python3': 'print("python3")',
			'/usr/bin/perl': 'print "perl\\n";',
			'/usr/bin/node': 'console.log("node")',
		};
		for (const [interpreter, body] of Object.entries(scripts)) {
			await sandbox.files.write('/tmp/script', `#!${interpreter}\n${body}\n`, { mode: 0o755 });
			expect(await run('/tmp/script')).toBe(`${interpreter.split('/').pop()}\n`);
		}
	});

	it('汎用Linux向けのNode.jsの配布バイナリを実行', async () => {
		const dist = `node-v22.12.0-linux-${arch === 'x86_64' ? 'x64' : 'arm64'}`;
		await run(`curl -fsSL https://nodejs.org/dist/v22.12.0/${dist}.tar.xz | tar xJ`);
		expect(await run(`./${dist}/bin/node -p process.version`)).toBe('v22.12.0\n');
	});

	it('uvで導入したPythonを実行', async () => {
		await run('uv python install 3.12');
		expect(await run('uv run --python 3.12 --no-project python -c "import ssl, sqlite3; print(42)"')).toBe('42\n');
	});

	it('venvにpipで導入したnumpy, grpcioをimport', async () => {
		await run('python3 -m venv venv && ./venv/bin/pip install -q numpy grpcio');
		expect(await run('./venv/bin/python -c "import numpy, grpc; print(numpy.ones(2).sum())"')).toBe('2.0\n');
	});

	it('Playwrightで導入したChromiumを起動, ページを操作', async () => {
		await run('mkdir -p pw && cd pw && npm init -y >/dev/null && npm i -s playwright@1.49 && npx playwright install chromium');
		const script = `require('playwright').chromium.launch().then(async b => {
			const p = await b.newPage();
			await p.setContent('<h1>ok</h1>');
			console.log(await p.textContent('h1'));
			await b.close();
		})`;
		await sandbox.files.write('/tmp/pw/launch.js', script);
		expect(await run('cd pw && node launch.js')).toBe('ok\n');
	});

	it('32ビットx86の配布バイナリを実行', async ctx => {
		if (arch !== 'x86_64') ctx.skip();
		const pool = 'https://deb.debian.org/debian/pool/main/h/hello';
		await run(
			`deb=$(curl -fsSL ${pool}/ | grep -o 'hello_[^"]*_i386.deb' | sort -V | tail -1) && curl -fsSLO ${pool}/$deb && mkdir -p i386 && cd i386 && ar x ../$deb && tar xf data.tar.*`,
		);
		expect(await run('./i386/usr/bin/hello')).toBe('Hello, world!\n');
	});
});
