# セルフホストガイド

`gateway`を1台起動し, VMを実行する各ホストで`orchestrator`を起動します。
対応環境は`x86_64-linux`および`aarch64-linux`です。
`orchestrator`から`gateway`の7443番ポートへ接続するため、`orchestrator`側で受信用のポートを開く必要はありません。

## orchestratorの要件

- Linux(`x86_64`または`aarch64`)
- `/dev/kvm`
- root権限
- btrfs上に配置された`-state-dir`
- `PATH`上に配置された`btrfs-progs`, `e2fsprogs`, `iproute2`, `nftables`, `procps`の各パッケージが提供するコマンド
- 初回起動時のOCIレジストリ(`ghcr.io`)への接続

## バイナリの取得

### GitHubのリリースからの取得

[GitHubのリリース](https://github.com/chan-mai/sandbox/releases)からアーキテクチャに合う`gateway-<バージョン>-linux-<amd64またはarm64>.tar.gz`と`orchestrator-<バージョン>-linux-<amd64またはarm64>.tar.gz`をダウンロードして展開します。
`orchestrator`のバージョンとゲストのイメージのバージョンには同じリリースのものを指定してください。

### Nixでのビルド

```sh
nix build github:chan-mai/sandbox#gateway
nix build github:chan-mai/sandbox#orchestrator
```

Nixパッケージの`orchestrator`には同じリビジョンでビルドしたゲストのイメージのディレクトリを指定する`-image`オプションがあらかじめ設定されています。

## 起動手順

### 1. gatewayの起動

環境変数`SANDBOX_WEBAUTHN_ORIGIN`にWebUIのオリジンを指定します(必須)。

```sh
sudo SANDBOX_WEBAUTHN_ORIGIN=https://sandbox.example.com \
  ./gateway -tunnel-advertise gateway.example.com:7443
```

ユーザが0人の状態でWebUIを開くと、最初のユーザを`admin`ロールとして登録できます。`gateway`の起動後は最初のユーザを速やかに登録してください。
2人目以降のユーザは`admin`ロールのユーザがWebUIのUsersページで作成する招待リンクから登録します。ホスト上では`sudo gateway invite -role admin`で招待リンクを発行できます。
WebUI(`web`ディレクトリ)を利用する場合は、環境変数`NUXT_SANDBOX_API_URL`(既定値`http://127.0.0.1:7070`)で`gateway`のURLを指定して起動します。

### 2. ノードの追加とorchestratorの起動

`admin`ロールのユーザがWebUIのNodesページで「Add node」からノードを追加すると、参加用のコマンドが表示されます。ホスト上では`sudo gateway add-node <ノード名>`で同じ操作を行えます。表示されたコマンドを`orchestrator`のホストで実行した後、`orchestrator`を起動します。

```sh
sudo ./orchestrator join gateway.example.com:7443 <参加トークン>
sudo ./orchestrator -image ghcr.io/chan-mai/sandbox-image:<バージョン> -shapes 2x2048,4x8192
```

参加トークンの有効期限は24時間です。参加トークンを使用できる回数は1回に限定されます。参加トークンはNodesページの「Join token」で再発行できます。`orchestrator`を7日以上停止した場合は、参加トークンを再発行して`orchestrator join`を再実行してください。

## ゲストのイメージ

ゲストのイメージはカーネル, initrd, ゲストの`/nix/store`を格納したstore disk, 静的リンクの`firecracker`と`jailer`, これらのファイルのsha256を記録したマニフェスト(`image.json`)で構成されます。
`-image`には`/`または`.`で始まるローカルのディレクトリのパス, もしくはタグまたはダイジェストを含むOCI参照を指定します。
`orchestrator`は起動時に`-image`のイメージを取り込みます。取り込み時には各ファイルのsha256を検証したうえで、検証後のファイルを`<state-dir>/images/<ID>`に保存します。
`-image`を別のイメージに変更して起動すると、新規VMには新しいイメージが使用されます。以前のイメージはそのイメージで作成したVMまたはスナップショットが存在する間保持されます。
非公開のレジストリを使用する場合は、`orchestrator`を実行するユーザの`docker login`の認証情報(`~/.docker/config.json`)が使用されます。

## VMの配置と可用性

新しいVMは空きメモリが最も多いノードに作成されます。
オフラインのノードのVMとスナップショットは一覧に表示されません。
これらを操作した場合の応答は`503`です。

## データの自動削除

- `orchestrator`は10分ごとに停止中または休止中のVMを確認し, 停止または休止を最初に検出した時刻をVMごとに記録します。
- 記録した時刻から`-delete-unused`の期間が経過したVMは削除されます。
  稼働中と一時停止中のVMは削除されず, VMを起動すると記録した時刻は消去されます。
- この機能を含むバージョンへ更新した時点で停止中または休止中のVMでは、更新後に最初に検出した時刻から期間が数えられます。
- 作成した時刻と最後にVMの復帰元として使用した時刻のうち新しい方から`-delete-unused`の期間が経過したスナップショットは削除されます。
- VMのディレクトリの`console.log`と`uffd.log`, および`<state-dir>/egress/proxy.log`は8MiBを超えると`.1`を付けた名前へ移され, 1世代分が保持されます。
  移した後から切り詰めるまでの間に書き込まれた内容は失われます。
- `admin`ロールのユーザがユーザを削除すると、全ノードにあるそのユーザのVM, スナップショット, 保存済みegressポリシも削除されます。
- オフラインのノードがある場合はアカウントだけが削除され, 応答は`503`です。
  全ノードがオンラインになった後に同じユーザの削除を再実行すると、残ったVM, スナップショット, 保存済みegressポリシが削除されます。

## egress制御

### 状態の保存とファイル

- `gateway`は`<state-dir>/egress.json`(パーミッション`0600`)にクレデンシャルを含むegressポリシを平文で保存します。VMを削除すると、`egress.json`から該当するエントリが削除されます。
- `gateway`は`<state-dir>/egress-policies.json`(パーミッション`0600`)にクレデンシャルを含む保存済みポリシを平文で保存します。
- 保存済みポリシの作成と更新には、ポリシ検証用エンドポイント(`POST /v1/egress/validate`)を持つバージョンの`orchestrator`が1台以上接続している必要があります。
- `gateway`は`<state-dir>/egress-ca.pem`と`<state-dir>/egress-ca-key.pem`にegress用ルートCAを保存します(このCAは`orchestrator`との接続に使用する内部CAとは別のCAです)。
- `orchestrator`が接続するたびに、`gateway`はノードの中間CA(有効期間30日)を発行してルートCAとともに送信し, そのノードのVMのegressポリシを再送します。
- `orchestrator`は`<state-dir>/egress`に中間CAの鍵と証明書を保存し, egressポリシ自体はメモリ上に限定して保持します。

### egressプロキシとベーススナップショット

- egressプロキシは`orchestrator egress-proxy`の子プロセスとして起動し, `orchestrator`の再起動後も動作を継続します(`orchestrator`の実行ファイルが変わった場合は置き換えられます)。
- egressプロキシは各VMのホスト側vethのアドレスのTCP 15080番, 15443番, 15053番とUDP 15053番で待ち受けます。
- ルールの`host`に一致する名前の問い合わせは`orchestrator`のホストの`/etc/resolv.conf`に記載された最初のネームサーバへ転送されます。
- ベーススナップショットにはルートCAが含まれます。`orchestrator`は`gateway`からルートCAを受信するまでベーススナップショットを作成せず, ルートCAが変わった場合は再作成します。

### 更新時の注意

- この機能を含むバージョンへ更新すると、egressポリシを持たない既存のVMではすべての外向き通信が拒否されます。必要に応じて`PUT /v1/vms/{id}/egress`でegressポリシを設定してください。
- 旧バージョンの`orchestrator`では`egress`を含む作成要求に対する応答は`400`です。
- egressルールでのプロトコル(`tcp`, `udp`, `icmp`)の指定とCIDRに対応したバージョンへ更新すると、`orchestrator`の起動時に既存のVMのネットワーク名前空間のnftablesの規則が新しい構成で再適用されます。
  再適用時には、それまでDNSの名前解決に連動して許可されていた`tcp`, `udp`, `icmp`の宛先が破棄されます。
  ゲストが再度名前解決すると、その宛先への通信は再び許可されます。
- `tcp`, `udp`, `icmp`の通信を監査ログへ記録する処理では、Linuxのカーネルモジュール`nfnetlink_log`(NFLOG)が使用されます。
  `orchestrator`のホストでこのモジュールを利用できる必要があります。
- 仕様の詳細は[egress制御](egress.md)を参照してください。

## 主なオプション

### gateway

| オプション | 既定値 | 説明 |
| --- | --- | --- |
| `-listen` | `127.0.0.1:7070` | HTTP APIの待ち受けアドレス |
| `-tunnel-listen` | `:7443` | `orchestrator`からの接続の待ち受けアドレス |
| `-tunnel-advertise` | WebUIのオリジンのホスト名と`-tunnel-listen`のポート | 参加用のコマンドに表示する接続先(`<ホスト>:<ポート>`) |
| `-state-dir` | `/var/lib/sandbox-gateway` | アカウント, ノード, 内部CA, egressポリシの保存先 |
| `-admin-socket` | `/run/sandbox-gateway/admin.sock` | `gateway invite`, `gateway enroll`, `gateway add-node`が接続するUnixドメインソケット(空文字で無効) |
| `-preview-domain` | `localhost` | プレビュー用ドメイン(空文字で無効) |
| `-public-url` | なし | `desktop_url`とポートプレビューのURLに使うオリジン(例: `https://sandbox.example.com`) |

### orchestrator

| オプション | 既定値 | 説明 |
| --- | --- | --- |
| `-image` | なし(Nixパッケージでは設定済み) | ゲストのイメージ(ローカルのディレクトリまたはOCI参照, 必須) |
| `-state-dir` | `/var/lib/sandbox` | VMおよびスナップショットのデータ保存先(btrfs上) |
| `-shapes` | なし | 既定のshape以外に許可する`<vCPU数>x<メモリMiB>`のカンマ区切り指定 |
| `-idle-hibernate` | `30m` | 自動休止までの時間(`0`で無効) |
| `-delete-unused` | `720h`(30日) | 停止中または休止中のVMと使用されていないスナップショットを自動で削除するまでの時間(`0`で無効) |
| `-huge-pages` | `2M` | ゲストメモリのhuge pages設定(`None`, `Transparent`, `2M`) |
| `-cgroup-parent` | `sandbox` | VMごとの親cgroup名(空文字で無効) |
