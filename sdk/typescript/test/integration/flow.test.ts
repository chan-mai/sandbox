import { afterAll, describe, expect, it } from 'vitest';
import { Client, Sandbox, SandboxError } from '../../src/index.js';

import type { SnapshotInfo } from '../../src/index.js';

// 要SANDBOX_API_URL, SANDBOX_API_TOKEN, -shapes 2x2048
const client = new Client();
const cleanup: Array<() => Promise<unknown>> = [];

afterAll(async () => {
	for (const fn of cleanup.reverse()) {
		// テスト内で削除済みの404は対象外
		await fn().catch((err: unknown) => {
			if (!(err instanceof SandboxError && err.status === 404)) console.error('cleanup failed', err);
		});
	}
});

describe('サンドボックスの一連の操作', { timeout: 180_000 }, () => {
	let sandbox: Sandbox;
	let snapshot: SnapshotInfo;

	it('vCPU数, メモリ量, 自動休止時間を指定して作成', async () => {
		const t0 = performance.now();
		sandbox = await Sandbox.create({ client, cpu: 2, memory: 2048, idleTimeout: 300 });
		cleanup.push(() => sandbox.delete());
		console.log(`create: ${Math.round(performance.now() - t0)}ms`);
		expect(sandbox.info.shape).toEqual({ vcpus: 2, memory_mib: 2048 });
		expect(sandbox.info.idle_timeout).toBe(300);
	});

	it('環境変数を渡してコマンド実行, 終了コードと標準出力を取得', async () => {
		const r = await sandbox.exec('echo $GREETING; nproc; exit 4', { env: { GREETING: 'hi' } });
		expect(r).toMatchObject({ exitCode: 4, stdout: 'hi\n2\n' });
	});

	it('ファイルの書込み, 読込み, 属性取得, 一覧取得, ディレクトリ作成, 削除', async () => {
		await sandbox.files.write('/root/sdk/hello.txt', 'hello from sdk\n', { mode: 0o600 });
		expect(await sandbox.files.readText('/root/sdk/hello.txt')).toBe('hello from sdk\n');
		expect(await sandbox.files.stat('/root/sdk/hello.txt')).toMatchObject({ type: 'file', size: 15, mode: '0600' });
		expect((await sandbox.files.list('/root/sdk')).map(e => e.name)).toEqual(['hello.txt']);
		await sandbox.files.mkdir('/root/sdk/tmp');
		await sandbox.files.remove('/root/sdk/tmp', { recursive: true });
	});

	it('PTYで入出力, 端末サイズ, 終了コードを取得', async () => {
		const pty = await sandbox.pty.create({ cols: 100, rows: 30 });
		let out = '';
		const dec = new TextDecoder();
		pty.onData(d => {
			out += dec.decode(d, { stream: true });
		});
		pty.write('echo pty-$((40+2)); stty size; exit 3\n');
		expect(await pty.exited).toBe(3);
		expect(out).toContain('pty-42');
		expect(out).toContain('30 100');
	});

	it('Processで標準入出力をバイナリのまま中継, 終了コードを取得', async () => {
		const proc = await sandbox.process.spawn(['sh', '-c', 'cat; echo "$GREETING" >&2; exit 4'], {
			cwd: '/root',
			env: { GREETING: 'hi' },
		});
		const stdout: Uint8Array[] = [];
		let stderr = '';
		proc.onStdout(d => stdout.push(d.slice()));
		proc.onStderr(d => {
			stderr += new TextDecoder().decode(d);
		});
		const input = Uint8Array.from({ length: 4096 }, (_, i) => i % 256);
		proc.write(input);
		proc.closeStdin();
		expect(await proc.exited).toBe(4);
		expect(Buffer.concat(stdout)).toEqual(Buffer.from(input));
		expect(stderr).toBe('hi\n');
	});

	it('CDP経由でブラウザへ接続, ページを操作', async () => {
		const browser = await sandbox.browser.connect();
		try {
			const context = browser.contexts()[0] ?? (await browser.newContext());
			const page = await context.newPage();
			await page.setContent('<title>sdk</title><p id=v>ok</p>');
			expect(await page.title()).toBe('sdk');
			expect(await page.evaluate(() => navigator.hardwareConcurrency)).toBe(2);
			await page.close();
		} finally {
			await browser.close();
		}
	});

	it('デスクトップの画面取得, ポインタ移動, ブラウザへのキー入力', async () => {
		const png = await sandbox.desktop.screenshot();
		expect(Array.from(png.subarray(1, 4))).toEqual([0x50, 0x4e, 0x47]);
		const size = await sandbox.desktop.screenSize();
		expect(size.width).toBeGreaterThan(0);

		await sandbox.desktop.move({ x: 123, y: 45 });
		expect((await sandbox.exec('xdotool getmouselocation')).stdout).toContain('x:123 y:45');

		const browser = await sandbox.browser.connect();
		try {
			const context = browser.contexts()[0] ?? (await browser.newContext());
			const page = await context.newPage();
			await page.setContent('<input id=q autofocus>');
			await page.bringToFront();
			await page.focus('#q');
			await sandbox.desktop.type('Hello');
			await sandbox.desktop.press('Ctrl+A');
			await sandbox.desktop.type('-x');
			await sandbox.desktop.press('Enter');
			// IMEモジュール経由のキー処理は非同期
			await expect.poll(() => page.inputValue('#q')).toBe('-x');
			await page.close();
		} finally {
			await browser.close();
		}
	});

	it('IMEのローマ字入力とクリップボード経由の貼付けで日本語を入力, ASCII以外のtypeは拒否', async () => {
		await expect(sandbox.desktop.type('日本語')).rejects.toMatchObject({ status: 400 });
		const browser = await sandbox.browser.connect();
		try {
			const context = browser.contexts()[0] ?? (await browser.newContext());
			const page = await context.newPage();
			await page.setContent('<input id=q>');
			await page.bringToFront();
			await page.focus('#q');
			await sandbox.desktop.press('Ctrl+Space');
			await sandbox.desktop.type('nihongo');
			await sandbox.desktop.press('Enter');
			await sandbox.desktop.press('Ctrl+Space');
			await sandbox.desktop.type('abc');
			await expect.poll(() => page.inputValue('#q')).toBe('にほんごabc');

			await page.fill('#q', '');
			await sandbox.desktop.paste('日本語テスト é 漢字かな交じり');
			await expect.poll(() => page.inputValue('#q')).toBe('日本語テスト é 漢字かな交じり');
			await page.close();
		} finally {
			await browser.close();
		}
	});

	it('デスクトップを録画, VM内のMP4をダウンロード', async () => {
		const recording = await sandbox.desktop.startRecording({ framerate: 10 });
		expect(recording.info.state).toBe('recording');
		await new Promise(r => setTimeout(r, 2000));
		const info = await recording.stop();
		expect(info.state).toBe('stopped');
		const mp4 = await recording.download();
		expect(mp4.byteLength).toBe(info.size);
		expect(new TextDecoder().decode(mp4.subarray(4, 8))).toBe('ftyp');
		const probe = await sandbox.exec(`ffprobe -v error -show_entries format=duration -of csv=p=0 ${recording.path}`);
		expect(Number(probe.stdout)).toBeGreaterThan(1);
		await recording.delete();
		expect((await sandbox.desktop.listRecordings()).map(r => r.id)).not.toContain(recording.id);
	});

	it('デスクトップのURLでHTMLを取得', async () => {
		const url = await sandbox.desktop.getURL();
		const res = await fetch(url);
		expect(res.status).toBe(200);
		expect(res.headers.get('content-type')).toContain('text/html');
	});

	it('ゲスト内ポートを公開, 公開URLで応答を取得', async () => {
		await sandbox.exec(
			'mkdir -p /tmp/site && echo preview-ok > /tmp/site/index.html && cd /tmp/site && (nohup python3 -m http.server 3000 >/dev/null 2>&1 &)',
		);
		const preview = await sandbox.exposePort(3000);
		let body = '';
		for (let i = 0; i < 20 && body === ''; i++) {
			const res = await fetch(preview.url);
			body = res.ok ? await res.text() : '';
			if (body === '') await new Promise(r => setTimeout(r, 250));
		}
		expect(body).toBe('preview-ok\n');
		expect(preview.expiresAt.getTime()).toBeGreaterThan(Date.now());
	});

	it('スナップショット作成, 休止後のexecで自動復帰', async () => {
		snapshot = await sandbox.snapshot();
		cleanup.push(() => Sandbox.deleteSnapshot(snapshot.id, { client }));
		expect(snapshot.shape).toEqual({ vcpus: 2, memory_mib: 2048 });
		expect((await sandbox.hibernate()).state).toBe('hibernated');
		expect((await sandbox.exec('cat /root/sdk/hello.txt')).stdout).toBe('hello from sdk\n');
		expect((await sandbox.refresh()).state).toBe('running');
	});

	it('スナップショットから別VMを復元, 元VMの変更は反映されない', async () => {
		await sandbox.files.write('/root/sdk/hello.txt', 'changed after snapshot\n');
		const t0 = performance.now();
		const fork = await Sandbox.restore(snapshot.id, { client, idleTimeout: 0 });
		cleanup.push(() => fork.delete());
		console.log(`restore: ${Math.round(performance.now() - t0)}ms`);
		expect(fork.id).not.toBe(sandbox.id);
		expect(fork.info.idle_timeout).toBe(0);
		expect(await fork.files.readText('/root/sdk/hello.txt')).toBe('hello from sdk\n');
		expect(await sandbox.files.readText('/root/sdk/hello.txt')).toBe('changed after snapshot\n');
	});

	it('スナップショットの一覧取得, 取得, 削除', async () => {
		expect((await Sandbox.listSnapshots({ client })).map(s => s.id)).toContain(snapshot.id);
		expect((await Sandbox.getSnapshot(snapshot.id, { client })).vm_id).toBe(sandbox.id);
		await Sandbox.deleteSnapshot(snapshot.id, { client });
		await expect(Sandbox.getSnapshot(snapshot.id, { client })).rejects.toMatchObject({ status: 404 });
	});
});
