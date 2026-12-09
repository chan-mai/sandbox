# TypeScript SDK

TypeScript SDK(`@chan-mai/sandbox`)を使ってVMの作成, コマンド実行, ファイル操作, デスクトップ操作, CDP接続を行えます。

## 要件とインストール

利用にはNode.js 26以上が必要です。

```bash
pnpm add @chan-mai/sandbox
```

Playwrightから接続する場合は、`playwright-core`(1.50以上, optionalなpeerDependency)もあわせてインストールしてください。

## 環境変数とClient設定

接続先URLとAPIキーは環境変数で設定します。

| 環境変数 | 内容 |
| --- | --- |
| `SANDBOX_API_URL` | gatewayのURL |
| `SANDBOX_API_TOKEN` | WebUIで発行したAPIキー |

これらの値は`Client`の引数(`apiURL`, `apiToken`)からも指定できます。

## 使用例

```ts
import { Sandbox } from '@chan-mai/sandbox';

const sandbox = await Sandbox.create({ cpu: 2, memory: 4096, egress: { rules: [{ host: 'example.com' }] } });
try {
	const result = await sandbox.exec('uname -a');
	console.log(result.stdout);

	await sandbox.files.write('/tmp/hello.txt', 'hello');

	const browser = await sandbox.browser.connect();
	const page = await browser.newPage();
	await page.goto('https://example.com');

	await sandbox.desktop.click({ x: 400, y: 200 });
	await sandbox.desktop.press('Ctrl+L');
	console.log(await sandbox.desktop.getURL());
} finally {
	await sandbox.delete();
}
```

`egress`を指定しない場合はすべての外向き通信が拒否されるため、この例では`example.com`への通信を許可しています。

## 主なAPI

| API | 内容 |
| --- | --- |
| `Sandbox.create` / `restore` / `get` / `list` | VMの作成, スナップショットからの復元, 取得, 一覧取得 |
| `Sandbox.listSnapshots` / `getSnapshot` / `deleteSnapshot` | スナップショットの一覧取得, 取得, 削除 |
| `exec` | コマンドの実行 |
| `files` | `read`, `readText`, `write`, `mkdir`, `list`, `stat`, `remove` |
| `pty.create` | PTYの作成 |
| `process.spawn` | シェルを介さないプログラムの起動(argvでプログラムと引数を指定, 標準入出力と標準エラー出力をバイナリのまま中継, 戻り値の`Process`で`onStdout`, `onStderr`, `write`, `closeStdin`, `close`, `exited`を使用) |
| `browser.connect` / `cdpEndpoint` | CDPでの接続, 接続先エンドポイントの取得 |
| `desktop` | `screenshot`, `screenSize`, `move`, `click`, `scroll`, `drag`, `type`, `press`, `paste`, `startRecording`, `listRecordings`, `getRecording` |
| `desktop.getURL` | デスクトップをWebブラウザで表示するURLの取得(`desktop`スコープ限定のアクセストークンを含む) |
| `exposePort` | ポートのプレビューURLの発行 |
| `rename` | VMの名前の変更(空文字の指定で名前を削除, 戻り値は更新後のVM情報) |
| `setEnv` / `updateEnv` | 環境変数の置換, 指定したキーの環境変数の更新(`updateEnv`では値が`null`のキーを削除, 戻り値は更新後のVM情報) |
| `updateEgress` | egressポリシの置換(`null`の指定ですべての外向き通信と名前解決を拒否) |
| `attachEgressPolicy` | 保存済みポリシまたはプリセットのattach(引数にポリシIDを指定) |
| `EgressPolicies.list` / `get` / `create` / `update` / `delete` | 保存済みポリシの一覧取得, 取得, 作成, 更新, 削除 |
| `egressLogs` | egressの監査ログの取得(`limit`で件数を指定) |
| `snapshot` / `hibernate` / `start` / `stop` / `pause` / `resume` / `delete` | スナップショット作成, 休止, 起動, 停止, 一時停止, 再開, 削除 |

`Sandbox.create`と`Sandbox.restore`のオプション`env`(`Record<string, string>`)にVM単位の環境変数を指定できます。
`setEnv(env)`で環境変数全体を置換できます。
`updateEnv(env)`で指定したキーに限定して環境変数を更新できます。
`updateEnv`で値に`null`を指定したキーは削除されます。
`setEnv`と`updateEnv`の戻り値は更新後のVM情報です。
環境変数のキーの一覧は`SandboxInfo.env_keys`で取得できます。
`setEnv`, `updateEnv`による更新ではデスクトップセッションが再起動されません。
このため、更新後の環境変数は実行中のデスクトップアプリに反映されません。
更新後の環境変数は以後に起動したプロセスに反映されます。
制約と反映の仕様は[HTTP API](api.md#環境変数)を参照してください。

## egress制御

`Sandbox.create`と`Sandbox.restore`のオプション`egress`にegressポリシ(`EgressPolicy`)を指定すると、ホスト上のegressプロキシはポリシに一致したリクエストに限定してクレデンシャルのヘッダを付与します。
`egress`を指定しない場合、VMのすべての外向き通信と名前解決が拒否されます。
ルール, クレデンシャル, 監査ログのエントリの型はそれぞれ`EgressRule`, `EgressCredential`, `EgressLogEntry`です。
ポリシの形式は[egress制御](egress.md)を参照してください。

```ts
import { Sandbox } from '@chan-mai/sandbox';

const sandbox = await Sandbox.create({
	egress: {
		rules: [
			{ host: 'api.github.com', methods: ['GET'], path: '/repos/**', credential: 'github' },
			{ host: 'registry.npmjs.org' },
		],
		credentials: {
			github: { header: 'Authorization', value: 'Bearer <トークン>' },
		},
	},
});
const logs = await sandbox.egressLogs({ limit: 100 });
```

`EgressPolicies`の`list()`, `get(id)`, `create(name, policy)`, `update(id, name, policy)`, `delete(id)`で保存済みポリシの一覧取得, 取得, 作成, 更新, 削除を行えます。
各メソッドの最後の引数には`SandboxOptions`を指定できます。
戻り値で取得する保存済みポリシの型は`SavedEgressPolicy`です。
`Sandbox.create`と`Sandbox.restore`のオプション`egressPolicy`にはポリシIDを指定できます。
`egressPolicy`と`egress`は併用できません。
作成後のVMには`sandbox.attachEgressPolicy(policyId)`でポリシをattachできます。
プリセットのIDは`EgressPresets.denyAll`(`'deny-all'`)と`EgressPresets.allowWeb`(`'allow-web'`)です。
VMにattach中のポリシIDは`SandboxInfo.egress_policy`で取得できます。
`EgressCredential.value`は省略可能です。
保存済みポリシの応答では`value`が省略されます。
更新時に`value`を省略したクレデンシャルでは保存済みの値が使用されます。

```ts
import { EgressPolicies, EgressPresets, Sandbox } from '@chan-mai/sandbox';

const saved = await EgressPolicies.create('github', {
	rules: [{ host: 'api.github.com', credential: 'github' }],
	credentials: {
		github: { header: 'Authorization', value: 'Bearer <トークン>' },
	},
});
const sandbox = await Sandbox.create({ egressPolicy: saved.id });

await sandbox.attachEgressPolicy(EgressPresets.allowWeb);
```

## アクセストークンの自動管理

SDKは用途ごとに最小限のスコープを持つアクセストークンを自動発行して使用します(`desktop.getURL`は`desktop`, `cdpEndpoint`と`connect`は`cdp`, `exec`などは`agent`)。
トークンの有効期限は1時間です。期限切れの5分前に自動で再発行されます。

## 管理者向けAPI

`admin`ロールのユーザは`@chan-mai/sandbox/admin`の`Admin`クラスで全ユーザのVM, スナップショット, ユーザ, APIキー, ノードの参照と操作を行えます。
`Admin`クラスの`vms.updateEgress(id, policy)`と`vms.egressLogs(id, { limit })`では他ユーザのVMのegressポリシの置換と監査ログの取得を行えます。
`Admin`クラスの`vms.attachEgressPolicy(id, policyId)`では他ユーザのVMへのポリシのattach, `egressPolicies.list({ owner })`では全ユーザの保存済みポリシとプリセットの一覧取得を行えます。

```ts
import { Admin } from '@chan-mai/sandbox/admin';

const vms = await new Admin().vms.list({ owner: 'bob' });
```
