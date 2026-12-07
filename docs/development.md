# 開発とテスト

## リポジトリ構成

| ディレクトリ | 説明 |
| --- | --- |
| `nix/guest` | ゲストのNixOS設定(`microvm.nix`, 既定のshapeは2 vCPU / 4096 MiB) |
| `agent` | ゲスト内で動作するGuest Agent(vsockの10001番ポートでコマンド実行, PTY, ファイル操作, デスクトップ操作, 録画のHTTP APIを提供) |
| `gateway` | 複数の`orchestrator`へVMの操作を中継するGo製のAPIサーバ |
| `orchestrator` | 各ホストで動作するGo製のVM管理サーバ |
| `web` | Nuxt製のWebUI |
| `sdk/typescript` | TypeScript SDK(npmパッケージ`@chan-mai/sandbox`) |

### ゲスト内のその他vsockポート

| サービス | vsockポート |
| --- | --- |
| Selkiesデスクトップ | `8080` |
| Chromium(CDP) | `9222` |

## 実行環境と隔離の仕組み

- ベーススナップショット: 新規VMは`orchestrator`起動時にバックグラウンドで作成するベーススナップショットから復元して起動します。
- FHS互換性: `nix-ld`による動的リンカ(`/lib64/ld-linux-x86-64.so.2`)と共有ライブラリの提供, `/bin/bash`, `/usr/bin/python3`, `/usr/bin/node`, `/usr/bin/perl`などの標準パス配置, x86_64環境での32ビットx86バイナリの実行, `uv`, `pip`, `npm`で導入したソフトウェアやPlaywrightが配布するChromiumの実行に対応しています。
- VMごとの隔離: JailerによるFirecrackerプロセスの隔離(PID名前空間を含む), cgroup v2によるCPU, メモリ, プロセス数の制限, ネットワーク名前空間とnftablesによる通信制御を実施します。
- egress制御: ゲストのTCP 80番, TCP 443番への通信とDNSの問い合わせはホスト上のegressプロキシへ透過的に転送されます。egressプロキシはVMごとのegressポリシーに一致した通信を許可し, 一致したリクエストにクレデンシャルのヘッダを付与します。

## 開発環境の構築

macOS上のLima VMでnested virtualizationを利用してLima VM内でFirecrackerを起動する構成です。

1. macOS側でLima VMを作成し, シェルに入ります。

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

起動後にmacOSのWebブラウザで[http://127.0.0.1:18080/](http://127.0.0.1:18080/)を開くとデスクトップが表示されます。[http://127.0.0.1:19222](http://127.0.0.1:19222)からはCDPに接続できます。

## テスト

`gateway`, `orchestrator`, Guest Agent, SDKのテストは以下のコマンドで実行します。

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

- 結合テストの実行前には`-shapes 2x2048`を付けて`gateway`へ参加した`orchestrator`と`gateway`を起動したうえで、WebUIでAPIキーを発行しておく必要があります。
- `test:fhs`の実行にはゲストからのインターネット接続が必要です。
- `test:integration`に含まれるegressの結合テストの実行にはゲストからの`postman-echo.com`, `example.com`, `example.org`へのインターネット接続が必要です。
