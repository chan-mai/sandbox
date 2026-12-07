# sandbox

![NixOS](https://img.shields.io/badge/NixOS-5277C3?style=flat-square&logo=nixos&logoColor=white)
![Firecracker](https://img.shields.io/badge/Firecracker-FF9900?style=flat-square)
![Xfce](https://img.shields.io/badge/Xfce-2284F2?style=flat-square&logo=xfce&logoColor=white)
![Selkies](https://img.shields.io/badge/Selkies-555555?style=flat-square)

microvm.nixで構築したNixOSゲストをFirecrackerのmicroVMとして起動するサンドボックス環境です。
TypeScript SDK, HTTP API, WebUIからVMの作成, コマンド実行, Chromiumおよびデスクトップの操作を行えます。

## 主な機能

- VM管理: vCPU数とメモリ量の指定, スナップショットの作成と復元, 停止と休止, 無操作時の自動休止とアクセス時の自動起動に対応します。
- コマンド実行とファイル操作: シェルコマンドの実行, PTYセッション, ファイルの読み書きと一覧取得を行えます。
- ブラウザとデスクトップ: CDP(Playwright対応)によるChromiumの操作, SelkiesによるXfceデスクトップの配信, GUI操作, MP4録画, fcitx5とMozcによる日本語入力を利用できます。
- ポートプレビュー: ゲスト内の任意のポートをHTTPで外部公開できます。
- egress制御: 既定で外向き通信を遮断し, ポリシーで許可した宛先への通信に限定してホスト側からクレデンシャルのヘッダを付与します。
- FHS互換: nix-ldと標準パスの配置によって汎用Linuxバイナリを実行できます。
- 隔離: Jailer, cgroup v2, ネットワーク名前空間でVMごとに隔離します。

## クイックスタート

利用には稼働中の`gateway`のURL(環境変数`SANDBOX_API_URL`)とWebUIで発行したAPIキー(環境変数`SANDBOX_API_TOKEN`)が必要です。
TypeScript SDKの実行にはNode.js 26以上が必要です。

```bash
pnpm add @chan-mai/sandbox
```

Playwrightから接続する場合は、`playwright-core`(1.50以上, optionalなpeerDependency)もあわせてインストールしてください。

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
すべてのAPIや`Admin`クラスの使い方は[SDKリファレンス](docs/sdk.md)を参照してください。

## ドキュメント

- [SDKリファレンス](docs/sdk.md): TypeScript SDKのAPI一覧, 管理者向けAPI, トークン管理
- [セルフホストガイド](docs/self-hosting.md): `gateway`と`orchestrator`の要件, 構築手順, オプション
- [HTTP APIリファレンス](docs/api.md): 認証, エンドポイント一覧, スコープ, ポートプレビュー
- [egress制御](docs/egress.md): 外向き通信の制限, クレデンシャル注入, 監査ログ
- [開発とテスト](docs/development.md): リポジトリ構成, 開発環境の構築, テストの実行方法
