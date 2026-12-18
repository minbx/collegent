# Collegent

English | [简体中文](README.zh-CN.md) | [日本語](README.ja.md)

**Collegent is under active development and not yet stable. It may contain significant defects, and features and data formats may change at any time.**

Self-hosted teams of AI agents that take on your tasks.

You tell one agent, the Commander, what you want done. It builds a team, hands out the work and reports back. A leader plans and reviews; members search the web, read pages and run code on isolated computers of their own. Every command an agent runs is recorded, and each acceptance criterion of a task is checked against that record, so the report shows what was proven and what was only claimed.

Each member of a team can use a different model: any provider that speaks the Anthropic Messages or OpenAI Chat protocol (Claude, OpenAI, DeepSeek, Mistral, Ollama, vLLM and others). The web console is in English, Chinese and Japanese.

## Deploy

You need Docker with Compose v2; a Linux host is recommended. The first start builds the images from source and takes a few minutes.

```bash
git clone https://github.com/minbx/collegent.git && cd collegent
cp .env.example .env    # set POSTGRES_PASSWORD and SEARXNG_SECRET to long random strings first
docker compose up -d --build
docker compose logs server | grep setup_token     # one-time setup code
```

Change the two defaults before the first start: the database takes its password when it is created, and the defaults are public.

Open <http://localhost:8180>, create the administrator account with the setup code, then add your model providers' API keys under Admin › Models › Endpoints. Keys are stored encrypted in the database, not in files.

### Access from other devices

By default the console listens on this machine only. To reach it over HTTPS from your network, set in `.env`:

```bash
BIND_ADDR=0.0.0.0
SITE_ADDRESS=https://192.168.1.10:8443   # this machine's LAN IP
TLS_DEFAULT_SNI=192.168.1.10
HTTPS_PORT=8443
```

Run `docker compose up -d` again and open `https://192.168.1.10:8443`. The certificate comes from Caddy's internal CA: download `/ca.crt` from that address once on each device and trust it.

### Sandbox isolation

Agents run code in containers managed by the `sandbox` service, the only service with access to Docker. Installing [gVisor](https://gvisor.dev/docs/user_guide/install/) (`runsc`) on the host adds a user-space kernel between those containers and the host; without it, plain containers are used.

### Update

```bash
git pull
docker compose up -d --build
```

Database migrations run on start. Tasks running during an update continue after it.

## Cautions

- **Wallets hold real money.** Agents can request transfers; transfers over the limits, to new addresses or in native coins wait for a person's approval.
- **Remote computers and the native sandbox mode are not isolated.** Agents' commands run on those machines with all the rights of the account you give them. Use dedicated machines or virtual machines and dedicated accounts.
- **Agent teams use a lot of tokens.** Watch the Cost page, and start with cheap models.

## License

[Apache License 2.0](LICENSE). Copyright 2026 minbx.

Third-party dependencies keep their own licenses. [go-ethereum](https://github.com/ethereum/go-ethereum), used by the wallet, is LGPL-3.0: when you distribute built binaries or images, keep its license notice and say where its source can be obtained.
