# egress制御

VM内にクレデンシャルを置かずに外部APIを利用できるように、ホスト上のegressプロキシはポリシに一致したリクエストに限定してクレデンシャルのヘッダを付与します。
`egress`を指定せずに作成したVMと`null`を指定したVMではすべての外向き通信と名前解決が拒否されます。
ポリシはスナップショットに保存されないため、スナップショットからの復元時に`egress`を指定しない場合もすべての通信が拒否されます。
保存済みポリシの取得, 一覧取得, 作成, 更新の応答にクレデンシャルの`value`は含まれません。
`egress`で直接指定したポリシを取得するAPIは存在しません。

## 保存済みポリシとプリセット

名前を付けて保存したegressポリシはVMの作成時, スナップショットからの復元時, VMの作成後にattachできます。
全ユーザ共通のプリセットとして次の2つが存在します。
プリセットは編集と削除ができません。

| ID | 名前 | ポリシ | 内容 |
| --- | --- | --- | --- |
| `deny-all` | Deny all | `null`相当 | すべての外向き通信と名前解決を拒否 |
| `allow-web` | Allow HTTP(S) only | `{"rules":[{"host":"*"}]}` | 全ホストへのHTTP(80番)とHTTPS(443番)を許可 |

- 保存済みポリシのIDは`egp-`と16進数8桁で構成されます。
- 名前は1〜64文字です。
  前後に空白を含む名前は指定できません。
  同じユーザ内で名前が重複する場合の応答は`409`です。
- 保存済みポリシを参照, 使用できるユーザは作成したユーザに限定されます。
- VMは保存済みポリシを参照で保持します。
  保存済みポリシを更新すると、変更内容はattach中のすべてのVMへ即時反映されます。
- 保存済みポリシを削除すると、attach中のVMのポリシは`deny-all`に切り替わります。
- 更新時に`value`を省略したクレデンシャルでは保存済みの値が維持されます。
  保存済みの値が存在しない場合の応答は`400`です。
- 保存済みポリシの作成時と更新時には、オンラインの`orchestrator`ノードでポリシの検証が行われます。
  不正なポリシに対する応答は`400`です。
  接続中のノードが存在しない場合の応答は`503`です。
- VMの応答の`egress_policy`フィールドにはattach中のポリシIDが含まれます。
  ポリシが設定されていない場合の値は`deny-all`です。
  `egress`(作成, 復元)または`PUT /v1/vms/{id}/egress`でポリシを直接指定した場合の値は`custom`です。
- `egress`と`egress_policy`を同時に指定した場合の応答は`400`です。

WebUIではサイドバーの「Egress policies」ページでプリセットと保存済みポリシの一覧表示, 作成, 編集, 削除を行えます。
ポリシの作成ページと編集ダイアログの「Add rule」メニューではルールのテンプレート(HTTP(S), HTTPS only, SSH, NTP, ICMP, ICMP echo request, FTP (passive), PostgreSQL)を追加できます。
テンプレートで追加したルールの`host`は空です。
テンプレートで追加したルールに設定されるポートは標準ポートに限定されます。
FTP (passive)のテンプレートで設定されるポートは21番です。
パッシブモードのデータ用ポート範囲は利用者が追加で指定します。
VMのポリシはVMの作成ダイアログ, 復元ダイアログ, Machinesページの各行のメニュー(Egress policy), VMのDetailsタブのEgressセクション(Change policy)で選択できます。

## ポリシの形式

```json
{
  "rules": [
    { "host": "api.github.com", "methods": ["GET"], "path": "/repos/**", "credential": "github" },
    { "host": "registry.npmjs.org" }
  ],
  "credentials": {
    "github": { "header": "Authorization", "value": "Bearer <トークン>" }
  }
}
```

| フィールド | 内容 |
| --- | --- |
| `rules` | ルールの配列(最大256件) |
| `credentials` | クレデンシャル名をキー, `header`と`value`を値とするオブジェクト(最大64件) |
| `rules[].host` | 完全一致のホスト名, `*.example.com`(サブドメインに一致, `example.com`自体には一致しない), `*`(全ホスト), IPv4アドレス, CIDR(例: `203.0.113.0/24`)のいずれか(必須) |
| `rules[].methods` | HTTPメソッドの配列 |
| `rules[].path` | `/`で始まるパスのパターン(`*`は1セグメント, `**`は0個以上のセグメントに一致) |
| `rules[].graphql` | `operations`(`query`, `mutation`, `subscription`)とオペレーション名の`names`(`allow`のルールではバッチリクエストのすべてのオペレーションが一致した場合に限定して許可) |
| `rules[].credential` | `credentials`のキー |
| `rules[].protocol` | `http`, `https`, `tcp`, `udp`, `icmp`のいずれか(省略時はHTTP(TCP 80番)とHTTPS(TCP 443番)の両方に適用, `ports`だけを指定して省略した場合は`tcp`として扱う, `http`は`credential`と併用不可, `tcp`, `udp`, `icmp`は`methods`, `path`, `graphql`, `credential`と併用不可) |
| `rules[].ports` | ポート番号(数値)または`"60000-60100"`形式の範囲の文字列の配列(`protocol`が`tcp`, `udp`の場合は必須, `http`, `https`, `icmp`では指定不可, `tcp`では53, 80, 443番, `udp`では53, 443番を含むポートと範囲は指定不可) |
| `rules[].icmp_types` | ICMPタイプ名(`echo-reply`, `destination-unreachable`, `source-quench`, `redirect`, `echo-request`, `router-advertisement`, `router-solicitation`, `time-exceeded`, `parameter-problem`, `timestamp-request`, `timestamp-reply`, `info-request`, `info-reply`, `address-mask-request`, `address-mask-reply`)の配列(`protocol`が`icmp`のルールに限定して指定可能, 省略時はすべてのタイプを許可) |
| `rules[].action` | `allow`または`deny`(省略時は`allow`, `deny`は`credential`と併用不可) |
| `credentials.<名前>.header` | 付与するヘッダ名(`Host`, `Connection`, `Content-Length`, `Transfer-Encoding`, `Upgrade`, `TE`, `Trailer`, `Keep-Alive`, `Proxy-Connection`は指定不可) |
| `credentials.<名前>.value` | ヘッダの値(1バイト以上16 KiB以下, CR, LF, NULは使用不可) |

未知のフィールドを含むポリシに対する応答は`400`です。

## 通信の制御と仕組み

### 共通の原則

- ゲストのTCP 80番とTCP 443番への通信, ゲストのDNS(`172.16.0.1`)への問い合わせはホスト上のegressプロキシへ透過的に転送されます。
  それ以外の宛先へのDNSは拒否されます。
  UDPとICMPの通信は、`protocol`が`udp`, `icmp`のルールで許可された宛先を除いて拒否されます。
- ルールは先頭から順に評価されます。
  最初に一致したルールが適用されます。
  最初に一致したルールの`action`が`deny`の場合、その通信は拒否されます。
  後ろのルールに一致する通信であっても拒否されます。
- `protocol`, `methods`, `path`, `graphql`のいずれも持たない`deny`のルールは、HTTP, HTTPS, TCP, UDP, ICMPのすべての通信と名前解決に適用されます。
  `protocol`を省略した`allow`のルールが適用される通信はHTTPとHTTPSに限定されます。
- ポリシで許可された宛先であっても、プライベートアドレス, ループバックアドレス, リンクローカルアドレスなどの場合は接続が拒否されます。

### DNS

- 名前解決の可否は、名前に一致するルールを先頭から順に評価して決まります。
  最初に一致したルールが`allow`のルールの場合、その名前は名前解決されます。
  最初に一致したルールが`protocol`, `methods`, `path`, `graphql`のいずれも持たない`deny`のルールの場合、DNSの応答はNXDOMAINです。
- `protocol`, `methods`, `path`, `graphql`のいずれかを持つ`deny`のルールは名前解決の判定に使用されません。
  その名前は後ろのルールで判定されます。
- どのルールの`host`にも一致しない名前に対するDNSの応答はNXDOMAINです。
- 名前解決される名前の問い合わせは`orchestrator`のホストの`/etc/resolv.conf`に記載された最初のネームサーバへ転送されます。

### HTTPSとHTTP

- HTTPS(443番)の宛先はTLSのSNIで判定され, 一致するルールがないホストへの接続は切断されます。
- 一致したルールが`host`だけを持つ場合、egressプロキシはTLSを復号せずにTCPで中継します。
- 一致したルールのいずれかが`methods`, `path`, `graphql`, `credential`を持つ場合、egressプロキシがTLSを終端してリクエストごとに判定します(HTTP/2, WebSocket, ストリーミングに対応)。
- SNIに最初に一致したルールが`methods`, `path`, `graphql`を持たない`deny`のルールの場合、egressプロキシは接続を切断します。
  対象は`protocol`を省略したルールと`protocol`が`https`のルールです。
  ただし、そのルールより前に`methods`, `path`, `graphql`, `credential`を持つルールが一致する場合、egressプロキシはTLSを終端してリクエストごとに判定します。
- TLS終端時、どのルールにも一致しないリクエスト, HTTPのHostヘッダがSNIと異なるリクエスト, 正規化されていないパスのリクエストに対する応答は`403`です。
- リクエストごとの判定で最初に一致したルールが`deny`のルールの場合、応答は`403`です。
- `graphql`を指定した`deny`のルールは、バッチリクエストのオペレーションのうち1つでも一致すれば適用されます。
  `graphql`を指定した`allow`のルールが適用されるのは、すべてのオペレーションが一致した場合に限定されます。
- `graphql`を指定した`deny`のルールは、GraphQLのリクエストとして解析できないリクエストにも適用されます。
  解析できないリクエストにはGraphQL以外のリクエスト, 構文が不正なリクエスト, 1 MiBを超えるボディのリクエストが含まれます。
  そのため、`deny`のルールで`graphql`を指定する場合は`path`(例: `/graphql`)と組み合わせます。
- 平文のHTTP(80番)ではリクエストごとにHostヘッダで判定が行われます。`credential`を持つルールに一致する対象はHTTPSのリクエストに限定されるため、平文のHTTPのリクエストにはクレデンシャルが付与されません。
- 一致したルールに`credential`がある場合、egressプロキシはそのヘッダを上書きして付与します。
- `protocol`に`http`を指定したルールは平文のHTTP(80番)のリクエストに限定して適用されます。
  クレデンシャルはHTTPSのリクエストに限定して付与されるため、`protocol`が`http`のルールには`credential`を指定できません。
- `protocol`に`https`を指定したルールはHTTPS(443番)の接続に限定して適用されます。
- `protocol`を省略したルールはHTTP(80番)とHTTPS(443番)の両方に適用されます。
  `methods`, `path`, `graphql`は`protocol`が`http`, `https`のルールと`protocol`を省略したルールで指定できます。
- `host`にIPv4アドレスまたはCIDRを指定したルールに一致する通信は、ゲストが接続先としてIPアドレスを直接指定した通信に限定されます。
  これらのルールを指定してもホスト名の名前解決は許可されません。
  DNSの応答はNXDOMAINのままです。
- 平文のHTTPでは、HostヘッダのIPアドレスがIPv4アドレスとCIDRのルールの判定に使用されます。
- HTTPSでは、SNIがIPv4アドレスとCIDRのルールの判定に使用されます。
  IPアドレスを指定した接続ではクライアントがSNIを送信しないため、その場合は元の宛先アドレスで判定が行われます。
- `host`にIPv4アドレスまたはCIDRを指定した`deny`のルールは、HTTPとHTTPSではHostヘッダまたはSNIのIPアドレスとの比較に限定して適用されます。
  ホスト名を指定したHTTPとHTTPSのリクエストは、名前解決の結果のアドレスがその範囲内であっても、このルールによって拒否されません。

### TCP, UDP, ICMP

- `protocol`が`tcp`, `udp`, `icmp`のルールと、`protocol`, `methods`, `path`, `graphql`のいずれも持たない`deny`のルールでは、ゲストが`host`に指定した名前(`*.example.com`を含む)をDNSで名前解決すると、応答に含まれるIPv4アドレスがそのルールに登録されます。
  登録されたアドレスへの通信のうちルールに一致する通信は、`allow`のルールでは許可され, `deny`のルールでは拒否されます。
  `tcp`, `udp`のルールで許可される通信はそのプロトコルで`ports`に指定したポートへの通信に限定されます。
  `icmp`のルールで`icmp_types`を省略した場合は、宛先へのすべてのタイプのICMPが許可されます。
  `icmp_types`を指定した場合に許可されるICMPは指定したタイプに限定されます。
  未知のタイプ名を指定した場合と`icmp`以外のルールで`icmp_types`を指定した場合の応答は`400`です。
- TCP, UDP, ICMPの通信もルールの順序で評価されます。
  最初に一致したルールが適用されます。
  たとえば`{"host":"github.com","protocol":"tcp","ports":[22],"action":"deny"}`の後ろに`{"host":"*","protocol":"tcp","ports":[22]}`がある場合、名前解決で得た`github.com`のアドレスへのTCP 22番は拒否され, ほかの宛先へのTCP 22番は許可されます。
- 名前解決で登録されたアドレスにルールが適用される期間はDNSのTTLと1時間の長い方です。
- `host`に名前を指定したルールでは、名前解決を経ずにIPアドレスへ直接接続する通信は許可されません。
- `host`に名前を指定した`deny`のルールが適用される通信は、ゲストがその名前を名前解決して登録されたアドレスへの通信に限定されます。
  名前解決を経ずにIPアドレスへ直接接続する通信は、`host`に`*`, IPv4アドレス, CIDRを指定した後ろの`allow`のルールに一致する場合に許可されます。
- `host`にIPv4アドレスまたはCIDRを指定したルールでは、ポリシの適用時点から名前解決を経ずに範囲内のアドレスへの通信が許可されます。
- `host`に`*`を指定したルールでは、名前解決を経ずにすべての宛先アドレスへの通信が許可されます。
  許可される通信はルールの`protocol`, `ports`, `icmp_types`に一致する通信に限定されます。
  このルールではすべての名前の名前解決が許可されます。
- ポリシを変更すると、それまでの名前解決によって登録された宛先は破棄されます。
  ポリシの変更にはVMのポリシの置換, attach, attach中の保存済みポリシの更新が含まれます。
  確立済みの接続は維持されます。
- `tcp`, `udp`, `icmp`の通信の内容は検査されません。
  たとえば22番ポートを許可すると、SSH以外の通信も許可されます。
- `tcp`, `udp`, `icmp`の通信では、新しい接続の許可と拒否が監査ログに記録されます。
  新しい接続とはTCPの接続開始と、UDPとICMPの新しい通信です。
  `tcp`, `udp`, `icmp`のルールに関するDNSの問い合わせも監査ログに記録されます。
- `tcp`では53, 80, 443番, `udp`では53, 443番を含むポートや範囲を指定できません。
  DNS, HTTP, HTTPSの通信をegressプロキシ経由に限定するためです。
  UDP 443番を除外する理由はQUIC(HTTP/3)によるHTTPSの判定の回避を防ぐためです。
- FTPを利用する場合は`tcp`のルールの`ports`に21番と接続先サーバのパッシブモードのデータ用ポート範囲を指定します(例: `{"host":"ftp.example.com","protocol":"tcp","ports":[21,"50000-51000"]}`)。
  アクティブモードのFTPには対応していません。

## TLS証明書と注意点

- TLSを終端する場合のサーバ証明書はノードごとの中間CAがホスト名ごとに発行します。
- ゲストのシステムの証明書バンドル(`/etc/ssl/certs/ca-certificates.crt`)と`browser`ユーザのChromiumが使用するNSSデータベースには`gateway`のegress用ルートCAが登録されます。
- 環境変数`SSL_CERT_FILE`, `NODE_EXTRA_CA_CERTS`, `REQUESTS_CA_BUNDLE`にはこの証明書バンドルのパスが設定されています。
- 独自の証明書ストアを使用するソフトウェア(`browser`以外のユーザ, たとえば`exec`で実行する`root`が起動したChromiumのNSSデータベース等)ではTLSを終端するホストへの接続で証明書の検証に失敗します。

## 監査ログ

- egressの監査ログは`GET /v1/vms/{id}/egress/logs`(またはSDKの`egressLogs`)で取得できます。
- 取得する各エントリには`time`, `protocol`(`http`, `https`, `tls`, `dns`, `tcp`, `udp`, `icmp`), `host`, `port`, `method`, `path`, `decision`(`allow`, `deny`), `credential`(付与したクレデンシャルの名前), `status`, `reason`が含まれます。
- `protocol`が`tcp`, `udp`, `icmp`のエントリは、egressプロキシを経由しない通信の新しい接続(TCPの接続開始, UDPとICMPの新しい通信)の許可と拒否の記録です。
  これらのエントリの`host`の値は宛先のIPv4アドレスです。
  `tcp`, `udp`のエントリの`port`の値は宛先ポートです。
  `icmp`のエントリの`method`の値はICMPタイプ名(例: `echo-request`)です。
- `tcp`, `udp`, `icmp`のエントリのうち、どのルールにも一致せずに拒否された通信の`reason`の値は`no matching rule`です。
  プライベートアドレス等への通信として拒否された通信の`reason`の値は`destination address is not allowed`です。
  `deny`のルールによって拒否された通信の`reason`の値は`denied by rule`です。
  この値は`tcp`, `udp`, `icmp`, `http`, `https`のエントリに共通です。
- `tcp`, `udp`, `icmp`のエントリの記録件数にはVMごとに上限が存在します。
  許可, ルール不一致による拒否, `deny`のルールによる拒否, プライベートアドレス等への拒否のそれぞれで、毎秒20件(瞬間的には40件)を超えた分は記録されません。
  上限を超えた場合も通信の許可と拒否は行われます。
- クレデンシャルの値は記録されません。
- ログはVMごとに8 MiBで1世代ローテーションされます。
- WebUIではVMのEgressタブに監査ログが表示されます。
  Egressタブでは`tcp`, `udp`のエントリのHostが`<アドレス>:<ポート>`の形式で表示されます。
