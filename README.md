# sandbox

![NixOS](https://img.shields.io/badge/NixOS-5277C3?style=flat-square&logo=nixos&logoColor=white)
![Firecracker](https://img.shields.io/badge/Firecracker-FF9900?style=flat-square)
![Xfce](https://img.shields.io/badge/Xfce-2284F2?style=flat-square&logo=xfce&logoColor=white)
![Selkies](https://img.shields.io/badge/Selkies-555555?style=flat-square)

[microvm.nix](https://github.com/microvm-nix/microvm.nix)で構築したNixOSゲストをFirecrackerのmicroVMとして起動するサンドボックス環境です。WebUIとSDKはgatewayへ接続します。gatewayは各ホストのorchestratorへVMの操作を中継します。ゲスト内にはXfceデスクトップとChromiumを備えており、[Selkies](https://github.com/selkies-project/selkies)を介してデスクトップ画面をWebブラウザへ配信します。

## 構成要素

| ディレクトリ | 説明 |
| --- | --- |
| `nix/guest` | ゲストのNixOS設定(microvm.nix)。既定のshapeは2 vCPU / 4096 MiB |
| `agent` | ゲスト内で動作するGuest Agent。vsockの10001番ポートでHTTP API(コマンド実行、PTY、ファイル操作、デスクトップ操作、録画)を提供 |
| `gateway` | 複数のorchestratorへVMの操作を中継するGo製のAPIサーバ。WebUIのバックエンドを兼ねる |
| `orchestrator` | 各ホストで動作するGo製のVM管理サーバ |
| `sdk/typescript` | TypeScript SDK(npmパッケージ `@chan-mai/sandbox`) |

ゲスト内の各サービスが使用するvsockポートは以下の通りです。

| サービス | vsockポート |
| --- | --- |
| Selkiesデスクトップ | 8080 |
| Chromium(CDP) | 9222 |

## 機能

### VM管理・スナップショット

- 既定のshapeおよびorchestratorの`-shapes`で許可された組み合わせから、vCPU数とメモリ量を選択してVMを作成できます。
- 新規VMは、orchestrator起動時にバックグラウンドで作成するベーススナップショットから復元して高速に起動します。
- スナップショットの作成・一覧取得・削除、およびスナップショットからの別VMの復元に対応しています。
- VMの停止・一時停止・再開・休止(hibernate)を行えます。
- 一定時間操作がないVMは自動で休止します(既定値は30分、VMごとに変更可能)。休止中・停止中のVMはアクセス時に自動で起動します。

### ゲスト操作・実行環境

- コマンド実行、PTY、ファイル操作(読み書き・一覧取得・削除)を利用できます。
- デスクトップのスクリーンショット、ポインタ移動、クリック、スクロール、キー入力(`Ctrl+Shift+B`などのショートカット対応)、クリップボード経由の貼り付け、MP4録画を行えます。
- CDPを通じてChromiumを操作でき、Playwrightからの接続にも対応しています。
- プレビュー機能により、ゲスト内のポートをHTTPで公開できます。
- fcitx5とMozcによる日本語入力を利用できます(`Ctrl+Space`で切り替え)。

### FHS互換性

- FHSを前提とするソフトウェアをそのまま実行できます。
  - `nix-ld`により、`/lib64/ld-linux-x86-64.so.2`などの動的リンカと共有ライブラリを提供します。
  - `/bin/bash`、`/usr/bin/python3`、`/usr/bin/node`、`/usr/bin/perl`などの標準パスを配置しています。
  - x86_64環境では32ビットx86バイナリの実行にも対応しています。
  - `uv`、`pip`、`npm`で導入したソフトウェアや、Playwrightが配布するChromiumを実行できます。

### 隔離・セキュリティ

- VMごとに以下の隔離を実施します。
  - JailerによるFirecrackerプロセスの隔離(PID名前空間を含む)
  - cgroup v2によるCPU・メモリ・プロセス数の制限
  - ネットワーク名前空間とnftablesによる通信制御

## SDKの利用

TypeScript SDKを使って、VMの作成、コマンド実行、ファイル操作、デスクトップ操作、CDP接続を行えます。

### インストール

利用にはNode.js 26以上が必要です。

```sh
pnpm add @chan-mai/sandbox
```

Playwrightから接続する場合は、`playwright-core`(1.50以上、optionalなpeerDependency)もあわせてインストールしてください。

### 環境変数

gatewayのURLとAPIキーは以下の環境変数で指定します。

| 環境変数 | 説明 |
| --- | --- |
| `SANDBOX_API_URL` | gatewayのURL |
| `SANDBOX_API_TOKEN` | WebUIで発行したAPIキー |

これらの値は、`Client`の引数(`apiURL`、`apiToken`)からも指定できます。

### 使用例

```ts
import { Sandbox } from '@chan-mai/sandbox';

const sandbox = await Sandbox.create({ cpu: 2, memory: 4096 });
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

### 主なAPI

| 名前 | 説明 |
| --- | --- |
| `Sandbox.create` / `restore` / `get` / `list` | VMの作成、スナップショットからの復元、取得、一覧取得 |
| `exec` | コマンドの実行 |
| `files` | `read`、`readText`、`write`、`mkdir`、`list`、`stat`、`remove` |
| `pty.create` | PTYの作成 |
| `browser.connect` / `cdpEndpoint` | CDPでの接続、接続先エンドポイントの取得 |
| `desktop` | `screenshot`、`screenSize`、`move`、`click`、`scroll`、`type`、`press`、`paste`、`startRecording`、`listRecordings` |
| `desktop.getURL` | デスクトップをWebブラウザで表示するURLの取得(`desktop`スコープ限定のアクセストークンを含む) |
| `exposePort` | ポートのプレビューURLの発行 |
| `snapshot` / `hibernate` / `start` / `stop` / `pause` / `resume` / `delete` | スナップショット作成、休止、起動、停止、一時停止、再開、削除 |

SDKは用途ごとに最小限のスコープを持つアクセストークンを自動発行して使用します(`getURL`は`desktop`、`cdpEndpoint`と`connect`は`cdp`、`exec`などは`agent`)。トークンの有効期限は1時間で、期限の5分前に自動で再発行されます。

adminロールのユーザは、`@chan-mai/sandbox/admin`の`Admin`クラスで全ユーザのVMとスナップショットを操作できます。

```ts
import { Admin } from '@chan-mai/sandbox/admin';

const vms = await new Admin().vms.list({ owner: 'bob' });
```

## gatewayとorchestratorの起動

gatewayを1台起動し、VMを実行する各ホストでorchestratorを起動します。対応環境は`x86_64-linux`および`aarch64-linux`です。orchestratorからgatewayの7443番ポートへ接続するため、orchestrator側で受信用のポートを開く必要はありません。

### 要件

orchestratorの要件は以下の通りです。

- Linux(`x86_64`または`aarch64`)
- `/dev/kvm`
- root権限
- btrfs上に配置された`-state-dir`
- `PATH`上に配置された`btrfs-progs`、`e2fsprogs`、`iproute2`、`nftables`、`procps`の各パッケージが提供するコマンド
- 初回起動時のOCIレジストリ(`ghcr.io`)への接続

### 取得

#### GitHubのリリースからの取得

[GitHubのリリース](https://github.com/chan-mai/sandbox/releases)から、アーキテクチャに合う`gateway-<バージョン>-linux-<amd64またはarm64>.tar.gz`と`orchestrator-<バージョン>-linux-<amd64またはarm64>.tar.gz`をダウンロードして展開します。

orchestratorのバージョンとゲストのイメージのバージョンには、同じリリースのものを指定してください。

#### Nixでのビルド

```sh
nix build github:chan-mai/sandbox#gateway
nix build github:chan-mai/sandbox#orchestrator
```

Nixパッケージのorchestratorには、同じリビジョンでビルドしたゲストのイメージのディレクトリを指定する`-image`オプションがあらかじめ設定されています。

### 手順

#### 1. gatewayの起動

環境変数`SANDBOX_WEBAUTHN_ORIGIN`にWebUIのオリジンを指定します(必須)。

```sh
sudo SANDBOX_WEBAUTHN_ORIGIN=https://sandbox.example.com \
  ./gateway -tunnel-advertise gateway.example.com:7443
```

ユーザが0人の状態でWebUIを開くと、最初のユーザをadminロールとして登録できます。gatewayの起動後は最初のユーザを速やかに登録してください。

2人目以降のユーザは、adminロールのユーザがWebUIのUsersのページで作成する招待リンクから登録します。ホスト上では`sudo gateway invite -role admin`で招待リンクを発行できます。

#### 2. ノードの追加

adminロールのユーザがWebUIのNodesのページで「Add node」からノードを追加すると、参加用のコマンドが表示されます。ホスト上では`sudo gateway add-node <ノード名>`で同じ操作を行えます。表示されたコマンドをorchestratorのホストで実行した後、orchestratorを起動します。

```sh
sudo ./orchestrator join gateway.example.com:7443 <参加トークン>
sudo ./orchestrator -image ghcr.io/chan-mai/sandbox-image:<バージョン> -shapes 2x2048,4x8192
```

参加トークンの有効期限は24時間です。参加トークンを使用できる回数は1回に限定されます。参加トークンはNodesのページの「Join token」で再発行できます。orchestratorを7日以上停止した場合は、参加トークンを再発行して`orchestrator join`を再実行してください。

### ゲストのイメージ

ゲストのイメージは、カーネル、initrd、ゲストの`/nix/store`を格納したstore disk、静的リンクの`firecracker`と`jailer`、これらのファイルのsha256を記録したマニフェスト(`image.json`)で構成されます。

`-image`には、`/`または`.`で始まるローカルのディレクトリのパスか、タグまたはダイジェストを含むOCI参照を指定します。

orchestratorは起動時に`-image`のイメージを取り込みます。取り込み時には各ファイルのsha256を検証し、検証後のファイルを`<state-dir>/images/<ID>`に保存します。

`-image`を別のイメージに変更して起動すると、新規VMには新しいイメージが使用されます。以前のイメージは、そのイメージで作成したVMまたはスナップショットが存在する間は保持されます。

非公開のレジストリを使用する場合は、orchestratorを実行するユーザの`docker login`の認証情報(`~/.docker/config.json`)が使用されます。

### VMの配置

新しいVMは空きメモリが最も多いノードに作成されます。オフラインのノードのVMとスナップショットは一覧に表示されません。これらを操作した場合の応答は`503`です。

### 主なオプション

#### gateway

| オプション | 既定値 | 説明 |
| --- | --- | --- |
| `-listen` | `127.0.0.1:7070` | HTTP APIの待ち受けアドレス |
| `-tunnel-listen` | `:7443` | orchestratorからの接続の待ち受けアドレス |
| `-tunnel-advertise` | WebUIのオリジンのホスト名と`-tunnel-listen`のポート | 参加用のコマンドに表示する接続先(`<ホスト>:<ポート>`) |
| `-state-dir` | `/var/lib/sandbox-gateway` | アカウント, ノード, 内部CAの保存先 |
| `-admin-socket` | `/run/sandbox-gateway/admin.sock` | `gateway invite`, `gateway enroll`, `gateway add-node`が接続するUnixドメインソケット(空文字で無効) |
| `-preview-domain` | `localhost` | プレビュー用ドメイン(空文字で無効) |

#### orchestrator

| オプション | 既定値 | 説明 |
| --- | --- | --- |
| `-image` | なし(Nixパッケージでは設定済み) | ゲストのイメージ(ローカルのディレクトリまたはOCI参照)。必須 |
| `-state-dir` | `/var/lib/sandbox` | VMおよびスナップショットのデータ保存先(btrfs上) |
| `-shapes` | なし | 既定のshape以外に許可する`<vCPU数>x<メモリMiB>`のカンマ区切り指定 |
| `-idle-hibernate` | `30m` | 自動休止までの時間(`0`で無効) |
| `-huge-pages` | `2M` | ゲストメモリのhuge pages設定(`None`、`Transparent`、`2M`) |
| `-cgroup-parent` | `sandbox` | VMごとの親cgroup名(空文字で無効) |

## HTTP API

gatewayのHTTP APIから、VM、スナップショット、アクセストークンを操作できます。

### 認証

認証方式は以下の2種類です。

- **`/v1/` API**: WebUIで発行したAPIキーを`Authorization: Bearer`ヘッダで送信します。
- **VM内サービスへのプロキシおよびプレビュー**: VM単位のアクセストークンを使用します。プロキシのパスは`/vms/{id}/desktop/`、`/vms/{id}/cdp/`、`/vms/{id}/agent/`です。

アクセストークンは`Authorization`ヘッダ、クエリパラメータ`access_token`、Cookieのいずれかで送信します(プレビューではクエリパラメータまたはCookieのみ)。クエリパラメータで認証すると、以降のリクエスト用にCookieが発行されます。

### 所有者とロール

adminロールを含むすべてのユーザについて、`/v1/vms`、`/v1/snapshots`で操作できる対象は自分が作成したVMとスナップショットに限定されます。adminロールのユーザは、`/v1/admin/vms`、`/v1/admin/snapshots`で全ユーザのVMとスナップショットを操作できます。所有者はクエリパラメータ`owner`, ノード名は`node`で指定できます。

### エンドポイント

| メソッド | パス | 説明 |
| --- | --- | --- |
| POST | `/v1/vms` | VMの作成 |
| GET | `/v1/vms` | VMの一覧取得 |
| GET | `/v1/vms/{id}` | VMの取得 |
| DELETE | `/v1/vms/{id}` | VMの削除 |
| POST | `/v1/vms/{id}/start` | VMの起動 |
| POST | `/v1/vms/{id}/stop` | VMの停止 |
| POST | `/v1/vms/{id}/pause` | VMの一時停止 |
| POST | `/v1/vms/{id}/resume` | VMの再開 |
| POST | `/v1/vms/{id}/hibernate` | VMの休止 |
| POST | `/v1/vms/{id}/snapshots` | スナップショットの作成 |
| GET | `/v1/snapshots` | スナップショットの一覧取得 |
| GET | `/v1/snapshots/{id}` | スナップショットの取得 |
| DELETE | `/v1/snapshots/{id}` | スナップショットの削除 |
| POST | `/v1/snapshots/{id}/restore` | スナップショットから新しいVMを作成 |
| POST | `/v1/vms/{id}/access` | アクセストークンの発行 |
| POST | `/v1/vms/{id}/ports/{port}/access` | プレビュー用アクセストークンとURLの発行(`preview`スコープ) |
| GET | `/v1/images` | イメージの一覧取得 |
| (各種) | `/v1/admin/vms...`、`/v1/admin/snapshots...` | `/v1/vms`、`/v1/snapshots`の操作を全ユーザのVMとスナップショットに対して実行(adminロール) |
| GET | `/v1/admin/nodes` | ノードの一覧取得(adminロール) |
| (各種) | `/v1/admin/nodes...` | ノードの追加, 削除, 参加トークンの再発行(adminロール, WebUIのセッションに限定) |

- `POST /v1/vms`: リクエストボディに`name`、`vcpus`、`memory_mib`、`idle_timeout`を指定できます。クエリパラメータ`wait=ready`を付けるとVMの起動完了まで待機してから応答し、`timeout`で待機時間の上限を指定できます。
- `POST /v1/vms/{id}/access`: クエリパラメータ`ttl`で有効期限(既定: `1h`、最大: `24h`)、`scopes`で付与するスコープ(カンマ区切り、省略時は全スコープ)を指定できます。レスポンスには`token`、`expires_at`、`scopes`に加え、付与されたスコープに応じた`desktop_url`、`cdp_url`、`agent_url`が含まれます。
- VMとスナップショットのレスポンスには、配置先のノード名を示す`node`が含まれます。

### アクセストークンのスコープ

| スコープ | アクセス対象 |
| --- | --- |
| `desktop` | `/vms/{id}/desktop/`(Selkies) |
| `cdp` | `/vms/{id}/cdp/`(Chromium DevTools Protocol) |
| `agent` | `/vms/{id}/agent/`(Guest Agent) |
| `preview` | ポートのプレビュー |

トークンが未指定または無効な場合は`401`、スコープが不足している場合は`403`を返します。

### プレビュー

ゲスト内のポートを`p<ポート>-<VM ID>.<プレビューのドメイン>`(例: `p3000-vm-0123abcd.localhost`)のホスト名で公開できます。ドメインはgatewayの`-preview-domain`で指定し、プレビュー用のアクセストークンとURLは`POST /v1/vms/{id}/ports/{port}/access`で発行します。

## 開発環境の構築

macOS上のLima VMでnested virtualizationを利用し、Lima VM内でFirecrackerを起動する構成です。

1. macOS側でLima VMを作成し、シェルに入ります。

```sh
nix develop
./dev/lima/up.sh
limactl shell sandbox-host
```

2. Lima VM内のリポジトリディレクトリでゲストをビルドして起動します。

```sh
runner=$(nix build --no-link --print-out-paths "path:.#runner")
sudo ./dev/fc/net-up.sh
sudo ./dev/fc/run.sh "$runner"
```

3. Lima VMの別シェルでvsockをTCPへ中継します。

```sh
sudo python3 ./dev/fc/vsock-proxy.py --vsock-port 8080 --listen-port 18080 &
sudo python3 ./dev/fc/vsock-proxy.py --vsock-port 9222 --listen-port 19222 &
```

起動後、macOSのWebブラウザで <http://127.0.0.1:18080/> を開くとデスクトップが表示されます。また、<http://127.0.0.1:19222> からCDPに接続できます。

## テスト

gateway, orchestrator, Guest Agent, SDKのテストは以下のコマンドで実行します。

```sh
# gateway, orchestrator, Guest Agent(Lima VM内)
(cd gateway && CGO_ENABLED=0 go test ./...)
(cd orchestrator && CGO_ENABLED=0 go test ./...)
(cd agent && CGO_ENABLED=0 go test ./...)

# SDKの単体テスト
cd sdk/typescript && pnpm test

# SDKの結合テスト(起動中のgatewayとorchestratorが必要)
SANDBOX_API_URL=http://127.0.0.1:7070 SANDBOX_API_TOKEN=<WebUIで発行したAPIキー> pnpm run test:integration
SANDBOX_API_URL=http://127.0.0.1:7070 SANDBOX_API_TOKEN=<WebUIで発行したAPIキー> pnpm run test:fhs
```

結合テストの実行前には、gatewayと、`-shapes 2x2048`を付けてgatewayへ参加したorchestratorを起動し、WebUIでAPIキーを発行しておく必要があります。また、`test:fhs`の実行にはゲストからのインターネット接続が必要です。
