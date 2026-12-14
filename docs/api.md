# HTTP API

`gateway`のHTTP APIからVM, スナップショット, アクセストークンを操作できます。

## 認証

- `/v1/` API: WebUIで発行したAPIキーを`Authorization: Bearer`ヘッダで送信します。
- VM内サービスへのプロキシとプレビュー: VM単位のアクセストークンを使用します。プロキシのパスは`/vms/{id}/desktop/`, `/vms/{id}/cdp/`, `/vms/{id}/agent/`です。

アクセストークンは`Authorization`ヘッダ, クエリパラメータ`access_token`, Cookieのいずれかで送信します(プレビューではクエリパラメータまたはCookieのみ)。クエリパラメータで認証すると、以降のリクエスト用にCookieが発行されます。

## 所有者とロール

`admin`ロールを含むすべてのユーザが`/v1/vms`と`/v1/snapshots`で操作できる対象は自分が作成したVMとスナップショットに限定されます。
`admin`ロールのユーザは`/v1/admin/vms`と`/v1/admin/snapshots`で全ユーザのVMとスナップショットを操作できます。クエリパラメータ`owner`で所有者, クエリパラメータ`node`でノード名を指定できます。

## エンドポイント

| メソッド | パス | 説明 |
| --- | --- | --- |
| POST | `/v1/vms` | VMの作成 |
| GET | `/v1/vms` | VMの一覧取得 |
| GET | `/v1/vms/{id}` | VMの取得 |
| PATCH | `/v1/vms/{id}` | VMの名前の変更 |
| DELETE | `/v1/vms/{id}` | VMの削除 |
| POST | `/v1/vms/{id}/start` | VMの起動 |
| POST | `/v1/vms/{id}/stop` | VMの停止 |
| POST | `/v1/vms/{id}/pause` | VMの一時停止 |
| POST | `/v1/vms/{id}/resume` | VMの再開 |
| POST | `/v1/vms/{id}/hibernate` | VMの休止 |
| POST | `/v1/vms/{id}/snapshots` | スナップショットの作成 |
| PUT | `/v1/vms/{id}/egress` | egressポリシの置換 |
| PUT | `/v1/vms/{id}/egress-policy` | 保存済みポリシまたはプリセットのattach |
| PUT | `/v1/vms/{id}/env` | 環境変数の置換 |
| PATCH | `/v1/vms/{id}/env` | 指定したキーの環境変数の更新 |
| GET | `/v1/vms/{id}/egress/logs` | egressの監査ログの取得 |
| GET | `/v1/egress-policies` | プリセットと保存済みポリシの一覧取得 |
| POST | `/v1/egress-policies` | 保存済みポリシの作成 |
| GET | `/v1/egress-policies/{id}` | 保存済みポリシの取得 |
| PUT | `/v1/egress-policies/{id}` | 保存済みポリシの更新 |
| DELETE | `/v1/egress-policies/{id}` | 保存済みポリシの削除 |
| GET | `/v1/snapshots` | スナップショットの一覧取得 |
| GET | `/v1/snapshots/{id}` | スナップショットの取得 |
| DELETE | `/v1/snapshots/{id}` | スナップショットの削除 |
| POST | `/v1/snapshots/{id}/restore` | スナップショットから新しいVMを作成 |
| POST | `/v1/vms/{id}/access` | アクセストークンの発行 |
| POST | `/v1/vms/{id}/ports/{port}/access` | プレビュー用アクセストークンとURLの発行(`preview`スコープ) |
| GET | `/v1/images` | イメージの一覧取得 |
| (各種) | `/v1/admin/vms...`, `/v1/admin/snapshots...` | `/v1/vms`, `/v1/snapshots`の操作を全ユーザのVMとスナップショットに対して実行(`admin`ロール) |
| GET | `/v1/admin/egress-policies` | 全ユーザの保存済みポリシとプリセットの一覧取得(`admin`ロール) |
| PUT | `/v1/admin/vms/{id}/egress-policy` | 他ユーザのVMへの保存済みポリシまたはプリセットのattach(`admin`ロール) |
| GET | `/v1/admin/nodes` | ノードの一覧取得(`admin`ロール) |
| (各種) | `/v1/admin/nodes...` | ノードの追加, 削除, 参加トークンの再発行(`admin`ロール, WebUIのセッションに限定) |

- `POST /v1/vms`: リクエストボディに`name`, `vcpus`, `memory_mib`, `idle_timeout`, `egress`(egressポリシ), `egress_policy`(ポリシID), `env`(環境変数, キーと値が文字列のオブジェクト)を指定できます。
  `egress`と`egress_policy`を同時に指定した場合の応答は`400`です。
  クエリパラメータ`wait=ready`を付けると、VMの起動完了まで待機してから応答します。
  `timeout`で待機時間の上限を指定できます。
- `PATCH /v1/vms/{id}`: リクエストボディの`name`(必須, 制約は`POST /v1/vms`と同じ)に新しい名前を指定します。空文字を指定すると名前を削除します。
- `PUT /v1/vms/{id}/egress`: リクエストボディにegressポリシのJSONまたは`null`を指定します。ポリシ全体が指定した内容に置き換えられます。成功時の応答は`204`です。不正なポリシを指定した場合の応答は`400`です。
- `PUT /v1/vms/{id}/env`, `PATCH /v1/vms/{id}/env`: リクエストボディに`{"env": {"KEY": "value"}}`の形式で環境変数を指定します。
  `env`は必須です。
  `PUT`では環境変数全体が指定した内容に置き換えられます。
  `PATCH`では指定したキーに限定して環境変数が更新されます。
  `PATCH`で値に`null`を指定したキーは削除されます。
  成功時の応答は`200`です。
  応答には更新後のVM情報が含まれます。
  環境変数に対応していない古いイメージのVMに対する応答は`409`です。
  `/v1/admin/vms/{id}/env`でも同じ操作を行えます。
- `GET /v1/vms/{id}/egress/logs`: クエリパラメータ`limit`(1〜1000, 既定: `100`)で取得件数を指定します。応答には新しいものから`limit`件のエントリが古い順に含まれます。
- `PUT /v1/vms/{id}/egress-policy`: リクエストボディの`policy_id`(必須)にポリシIDを指定します。
  指定できるポリシはVM所有者の保存済みポリシとプリセットに限定されます。
  成功時の応答は`204`です。
- `GET /v1/egress-policies`: 応答にはプリセットと自分の保存済みポリシが含まれます。
  プリセットが先頭に並び、保存済みポリシは作成順に並びます。
- `POST /v1/egress-policies`: リクエストボディに`{"name": ..., "policy": <egressポリシ>}`を指定します。
  成功時の応答は`201`です。
- `PUT /v1/egress-policies/{id}`: リクエストボディの形式は`POST /v1/egress-policies`と同じです。
  保存済みポリシ全体が指定した内容に置き換えられます。
  プリセットに対する応答は`409`です。
- `DELETE /v1/egress-policies/{id}`: 成功時の応答は`204`です。
- `GET /v1/admin/egress-policies`: 応答には全ユーザの保存済みポリシとプリセットが含まれます。
  クエリパラメータ`owner`で所有者を指定できます。
- `PUT /v1/admin/vms/{id}/egress-policy`: 指定できるポリシはVM所有者の保存済みポリシとプリセットに限定されます。
- ポリシ一覧の各要素には`id`, `name`, `owner`, `preset`(プリセットでは`true`), `policy`(Deny allでは`null`), `vms`(attach中のVMのID), `created_at`, `updated_at`が含まれます。
- `POST /v1/snapshots/{id}/restore`: リクエストボディに`egress`(egressポリシ)または`egress_policy`(ポリシID)を指定できます。
  `egress`と`egress_policy`を同時に指定した場合の応答は`400`です。
  リクエストボディに`env`(環境変数, キーと値が文字列のオブジェクト)を指定できます。
- `POST /v1/vms/{id}/access`: クエリパラメータ`ttl`で有効期限(既定: `1h`, 最大: `24h`), `scopes`で付与するスコープ(カンマ区切り, 省略時は全スコープ)を指定できます。レスポンスには`token`, `expires_at`, `scopes`に加え、付与されたスコープに応じた`desktop_url`, `cdp_url`, `agent_url`が含まれます。
  `-public-url`を指定した場合は、`desktop_url`に`-public-url`のスキームとホストが使われます。
  `-public-url`が未指定の場合は、`desktop_url`にリクエストのスキーム(TLSまたは`X-Forwarded-Proto`, 未指定時は`http`)と`Host`が使われます。
  `cdp_url`と`agent_url`には常にリクエストのスキームと`Host`が使われます。
- レスポンスの`node`フィールド: VMとスナップショットのレスポンスには配置先のノード名を示す`node`が含まれます。
- レスポンスの`egress_policy`フィールド: VMのレスポンスにはattach中のポリシIDを示す`egress_policy`が含まれます。
- レスポンスの`env_keys`フィールド: VMのレスポンスには環境変数のキーの一覧(昇順)を示す`env_keys`が含まれます。
  環境変数の値はゲスト内に限定して保存されます。
  APIの応答には環境変数の値が含まれません。

egressポリシの形式, 保存済みポリシ, 制御の仕様は[egress制御](egress.md)を参照してください。

## 環境変数

VM単位で設定した環境変数は`exec`, `process`, PTY, デスクトップセッション(Xfce, Chromium)のプロセスに設定されます。
`exec`, `process`のリクエストで個別に指定した`env`はVM単位の環境変数より優先されます。

スナップショットに環境変数は引き継がれません。
スナップショットから復元したVMには、`POST /v1/snapshots/{id}/restore`の`env`で指定した環境変数に限定して設定されます。
`env`を省略した場合、復元したVMに環境変数は設定されません。

VMの作成時と復元時は、環境変数を設定した後にデスクトップセッション(Xfce, Chromium)を再起動して環境変数を反映します。
環境変数の値が変わらない場合、デスクトップセッションは再起動されません。
`PUT`, `PATCH`による更新ではデスクトップセッションが再起動されません。
このため、更新後の環境変数は実行中のデスクトップアプリに反映されません。
更新後の環境変数は以後に起動したプロセスに反映されます。
VMを停止してから再度起動した場合(コールドブート)も環境変数は維持されます。
コールドブートでは起動時に環境変数がデスクトップセッションへ再設定されます。
休止中または停止中のVMに対する`PUT`, `PATCH`では、VMを起動してから環境変数を適用します。

| 対象 | 制約 |
| --- | --- |
| キー | `^[A-Za-z_][A-Za-z0-9_]*$`に一致する128バイト以内の文字列 |
| 指定できないキー | `HOME`, `USER`, `LOGNAME`, `SHELL`, `PATH`, `DISPLAY`, `XAUTHORITY`, `XDG_RUNTIME_DIR`, `DBUS_SESSION_BUS_ADDRESS` |
| 値 | タブと改行以外の制御文字を含まない32KiB以内のUTF-8文字列 |
| 個数 | 最大128個 |
| 合計サイズ | キーと値の合計で256KiB以内 |

## アクセストークンのスコープ

| スコープ | アクセス対象 |
| --- | --- |
| `desktop` | `/vms/{id}/desktop/`(Selkies) |
| `cdp` | `/vms/{id}/cdp/`(Chromium DevTools Protocol) |
| `agent` | `/vms/{id}/agent/`(Guest Agent) |
| `preview` | ポートのプレビュー |

トークンが未指定または無効な場合は`401`, スコープが不足している場合は`403`を返します。

## ポートプレビュー

ゲスト内のポートを`p<ポート>-<VM ID>.<プレビューのドメイン>`(例: `p3000-vm-0123abcd.localhost`)のホスト名で公開できます。
ドメインは`gateway`の`-preview-domain`で指定します。
プレビュー用のアクセストークンとURLは`POST /v1/vms/{id}/ports/{port}/access`で発行します。
`-public-url`を指定した場合は、URLに`-public-url`のスキームとポート番号が使われます。
`-public-url`にポート番号がない場合、URLのポート番号は省略されます。
`-public-url`が未指定の場合は、リクエストのスキームとポート番号が使われます。
