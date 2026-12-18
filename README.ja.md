# Collegent

[English](README.md) | [简体中文](README.zh-CN.md) | 日本語

あなたのタスクを引き受ける、セルフホスト型の AI エージェントチーム。

やりたいことを 1 つのエージェント（メインエージェント）に伝えるだけで、チームを編成し、作業を割り当て、結果を報告します。リーダーは計画とレビューを担当し、メンバーはウェブを検索し、ページを読み、それぞれの隔離されたコンピューターでコードを実行します。エージェントが実行したコマンドはすべて記録され、タスクの検収基準はその記録と照合されるため、報告では証明されたことと主張されただけのことが区別されます。

チームのメンバーはそれぞれ別のモデルを使えます。Anthropic Messages または OpenAI Chat プロトコルに対応したプロバイダーなら接続できます（Claude、OpenAI、DeepSeek、Mistral、Ollama、vLLM など）。ウェブ画面は日本語、英語、中国語に対応しています。

## デプロイ

Docker と Compose v2 が必要です。Linux ホストを推奨します。初回起動時にソースからイメージをビルドするため、数分かかります。

```bash
git clone https://github.com/minbx/collegent.git && cd collegent
docker compose up -d --build
docker compose logs server | grep setup_token     # 1 回限りの初期化コード
```

<http://localhost:8180> を開き、初期化コードで管理者アカウントを作成してから、「管理 › モデル › 接続先」でモデルプロバイダーの API キーを入力します。キーはファイルではなく、データベースに暗号化して保存されます。

### 他の端末からのアクセス

既定ではこのマシンからしかアクセスできません。LAN 内から HTTPS でアクセスするには、`.env.example` を `.env` にコピーして次のように設定します。

```bash
BIND_ADDR=0.0.0.0
SITE_ADDRESS=https://192.168.1.10:8443   # このマシンの LAN IP
TLS_DEFAULT_SNI=192.168.1.10
HTTPS_PORT=8443
```

もう一度 `docker compose up -d` を実行し、`https://192.168.1.10:8443` を開きます。証明書は Caddy の内部 CA が発行します。各端末でこのアドレスから `/ca.crt` を一度ダウンロードし、信頼してください。

### サンドボックスの隔離

エージェントは `sandbox` サービスが管理するコンテナでコードを実行します。Docker にアクセスできるのはこのサービスだけです。ホストに [gVisor](https://gvisor.dev/docs/user_guide/install/)（`runsc`）をインストールすると、コンテナとホストの間にユーザー空間カーネルが加わります。インストールしていない場合は通常のコンテナを使います。

### 更新

```bash
git pull
docker compose up -d --build
```

データベースのマイグレーションは起動時に実行されます。更新中に実行されていたタスクは、更新後に続きから再開します。

## ライセンス

[Apache License 2.0](LICENSE)。Copyright 2026 minbx。

サードパーティの依存関係はそれぞれのライセンスに従います。ウォレットで使っている [go-ethereum](https://github.com/ethereum/go-ethereum) は LGPL-3.0 です。ビルドしたバイナリやイメージを配布する場合は、そのライセンス表示を残し、ソースコードの入手先を明記してください。
