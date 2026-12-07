# egress制御

VM内にクレデンシャルを置かずに外部APIを利用できるように、ホスト上のegressプロキシはポリシーに一致したリクエストに限定してクレデンシャルのヘッダを付与します。
`egress`を指定せずに作成したVMと`null`を指定したVMではすべての外向き通信と名前解決が拒否されます。
ポリシーはスナップショットに保存されないため、スナップショットからの復元時に`egress`を指定しない場合もすべての通信が拒否されます。
クレデンシャルを取得するAPIとポリシーを取得するAPIは存在しません。

## ポリシーの形式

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
| `rules[].host` | 完全一致のホスト名, `*.example.com`(サブドメインに一致, `example.com`自体には一致しない), `*`(全ホスト), IPv4アドレスのいずれか(必須) |
| `rules[].methods` | HTTPメソッドの配列 |
| `rules[].path` | `/`で始まるパスのパターン(`*`は1セグメント, `**`は0個以上のセグメントに一致) |
| `rules[].graphql` | `operations`(`query`, `mutation`, `subscription`)とオペレーション名の`names`(バッチリクエストではすべてのオペレーションが一致した場合に限定して許可) |
| `rules[].credential` | `credentials`のキー |
| `rules[].ports` | 53, 80, 443番以外のTCPポートの配列(`methods`, `path`, `graphql`, `credential`と併用不可, `host`に`*`は指定不可) |
| `credentials.<名前>.header` | 付与するヘッダ名(`Host`, `Connection`, `Content-Length`, `Transfer-Encoding`, `Upgrade`, `TE`, `Trailer`, `Keep-Alive`, `Proxy-Connection`は指定不可) |
| `credentials.<名前>.value` | ヘッダの値(1バイト以上16 KiB以下, CR, LF, NULは使用不可) |

未知のフィールドを含むポリシーに対する応答は`400`です。

## 通信の制御と仕組み

### 共通の原則

- ゲストのTCP 80番とTCP 443番への通信, ゲストのDNS(`172.16.0.1`)への問い合わせはホスト上のegressプロキシへ透過的に転送されます。それ以外の宛先へのDNS, UDP, ICMPは拒否されます。
- ルールは先頭から順に評価されます。最初に一致したルールが適用されます。
- ポリシーで許可された宛先であっても、プライベートアドレス, ループバックアドレス, リンクローカルアドレスなどの場合は接続が拒否されます。

### DNS

- どのルールの`host`にも一致しない名前に対するDNSの応答はNXDOMAINです。
- ルールの`host`に一致する名前の問い合わせは`orchestrator`のホストの`/etc/resolv.conf`に記載された最初のネームサーバへ転送されます。

### HTTPSとHTTP

- HTTPS(443番)の宛先はTLSのSNIで判定され, 一致するルールがないホストへの接続は切断されます。
- 一致したルールが`host`だけを持つ場合、egressプロキシはTLSを復号せずにTCPで中継します。
- 一致したルールのいずれかが`methods`, `path`, `graphql`, `credential`を持つ場合、egressプロキシがTLSを終端してリクエストごとに判定します(HTTP/2, WebSocket, ストリーミングに対応)。
- TLS終端時、どのルールにも一致しないリクエスト, HTTPのHostヘッダがSNIと異なるリクエスト, 正規化されていないパスのリクエストに対する応答は`403`です。
- 平文のHTTP(80番)ではリクエストごとにHostヘッダで判定が行われます。`credential`を持つルールに一致する対象はHTTPSのリクエストに限定されるため、平文のHTTPのリクエストにはクレデンシャルが付与されません。
- 一致したルールに`credential`がある場合、egressプロキシはそのヘッダを上書きして付与します。

### その他のTCPポート

- 80番と443番以外のTCPで、`ports`を持つルールの`host`をゲストがDNSで名前解決すると、応答に含まれるIPv4アドレスとそのポートへの接続が許可されます。
- 許可の有効期間はDNSのTTLと1時間の長い方です。
- 名前解決を経ないIPアドレスへの直接接続は許可されません。

## TLS証明書と注意点

- TLSを終端する場合のサーバ証明書はノードごとの中間CAがホスト名ごとに発行します。
- ゲストのシステムの証明書バンドル(`/etc/ssl/certs/ca-certificates.crt`)と`browser`ユーザのChromiumが使用するNSSデータベースには`gateway`のegress用ルートCAが登録されます。
- 環境変数`SSL_CERT_FILE`, `NODE_EXTRA_CA_CERTS`, `REQUESTS_CA_BUNDLE`にはこの証明書バンドルのパスが設定されています。
- 独自の証明書ストアを使用するソフトウェア(`browser`以外のユーザ, たとえば`exec`で実行する`root`が起動したChromiumのNSSデータベース等)ではTLSを終端するホストへの接続で証明書の検証に失敗します。

## 監査ログ

- egressの監査ログは`GET /v1/vms/{id}/egress/logs`(またはSDKの`egressLogs`)で取得できます。
- 取得する各エントリには`time`, `protocol`(`http`, `https`, `tls`, `dns`), `host`, `method`, `path`, `decision`(`allow`, `deny`), `credential`(付与したクレデンシャルの名前), `status`, `reason`が含まれます。
- クレデンシャルの値は記録されません。
- ログはVMごとに8 MiBで1世代ローテーションされます。
