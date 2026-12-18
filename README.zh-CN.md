# Collegent

[English](README.md) | 简体中文 | [日本語](README.ja.md)

**本项目仍处于开发阶段，尚不稳定，可能存在较多缺陷；功能和数据格式可能随时变更。**

自托管的 AI 智能体团队，替你完成任务。

你只需要告诉一个智能体——主智能体——要做什么，它会组建团队、分派工作，再把结果汇报给你。队长负责规划和审核；队员上网搜索、读网页，在各自隔离的电脑上运行代码。智能体执行的每条命令都有记录，任务的每条验收标准都会拿这份记录来核对，报告里分得清哪些是证实了的，哪些只是声称做到了。

团队里每个成员都可以用不同的模型：支持 Anthropic Messages 或 OpenAI Chat 协议的服务商都能接入（Claude、OpenAI、DeepSeek、Mistral、Ollama、vLLM 等）。网页界面支持中文、英文和日文。

## 部署

需要 Docker 和 Compose v2，推荐 Linux 主机。第一次启动会从源码构建镜像，需要几分钟。

```bash
git clone https://github.com/minbx/collegent.git && cd collegent
cp .env.example .env    # 先把 POSTGRES_PASSWORD 和 SEARXNG_SECRET 改成足够长的随机字符串
docker compose up -d --build
docker compose logs server | grep setup_token     # 一次性的初始化口令
```

这两个默认值要在第一次启动前改掉：数据库的密码在创建时就定下了，而默认值是公开的。

打开 <http://localhost:8180>，用初始化口令创建管理员账号，然后在「管理 › 模型 › 接入」里填写模型服务商的 API Key。Key 加密保存在数据库里，不写在文件中。

### 从其他设备访问

默认只能在本机访问。要在局域网里通过 HTTPS 访问，在 `.env` 里设置：

```bash
BIND_ADDR=0.0.0.0
SITE_ADDRESS=https://192.168.1.10:8443   # 本机的局域网 IP
TLS_DEFAULT_SNI=192.168.1.10
HTTPS_PORT=8443
```

再执行一次 `docker compose up -d`，打开 `https://192.168.1.10:8443`。证书由 Caddy 的内部 CA 签发：每台设备从这个地址下载一次 `/ca.crt` 并设为信任。

### 沙箱隔离

智能体在容器里运行代码，这些容器由 `sandbox` 服务管理，它是唯一能访问 Docker 的服务。在主机上安装 [gVisor](https://gvisor.dev/docs/user_guide/install/)（`runsc`）后，容器和主机之间会多一层用户态内核；没装的话使用普通容器。

### 更新

```bash
git pull
docker compose up -d --build
```

数据库迁移在启动时自动执行。更新时正在跑的任务，更新完会接着做。

## 注意事项

- **钱包里是真钱。** 智能体可以申请转账；超过上限、转给新地址或转出原生币的申请，要等人批准。
- **远程电脑和沙箱的本机模式没有隔离。** 智能体的命令直接在那些机器上执行，拥有你给它的账号的全部权限。请使用专门的机器或虚拟机，以及专用账号。
- **智能体团队很费 token。** 留意「成本」页，先从便宜的模型用起。

## 许可证

[Apache License 2.0](LICENSE)。Copyright 2026 minbx。

第三方依赖沿用各自的许可证。钱包用到的 [go-ethereum](https://github.com/ethereum/go-ethereum) 是 LGPL-3.0：分发编译好的程序或镜像时，请保留它的许可声明，并说明从哪里可以获取它的源码。
