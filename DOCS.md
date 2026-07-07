# crfl — Cloud Reflection Relay

## 概述

crfl 是一个轻量级的 **NAT 穿透中继工具**，用于在位于 NAT 或防火墙后的两台机器之间建立双向通信通道。它基于自定义二进制帧协议和 yamux 多路复用，支持 TCP/UDP 转发、TUN 虚拟组网、TLS 加密和密码认证。

### 核心概念

```
机器A (NAT后)                    公网VPS                      机器B (NAT后)
┌──────────────┐           ┌──────────────┐           ┌──────────────┐
│ crflc -f 80  │──TCP/TLS──→│    crfls     │←──TCP/TLS──│ crflc -l 8080│
│              │           │   -p 3862    │           │              │
│ HTTP :80     │           │   -n 10      │           │ localhost:8080│
└──────────────┘           └──────────────┘           └──────────────┘
    Forwarder                   Server                    Listener
```

- **crfls (Server)**：部署在有公网 IP 的机器上，负责在客户端之间转发数据
- **crflc (Client)**：部署在 NAT 后的机器上，有两种角色：
  - **Forwarder** (`-f`)：将本地端口暴露给中继网络
  - **Listener** (`-l`)：在本地监听端口，接收来自中继网络的数据

---

## 技术栈

| 组件 | 技术选型 | 说明 |
|------|----------|------|
| **语言** | Go 1.26+ | 编译为单一静态二进制，无运行时依赖 |
| **多路复用** | [hashicorp/yamux](https://github.com/hashicorp/yamux) v0.1.2 | 基于 TCP 的流多路复用，一条物理连接承载多条逻辑流 |
| **TUN 设备** | [songgao/water](https://github.com/songgao/water) | 跨平台 TUN/TAP 虚拟网卡操作库 |
| **认证** | crypto/hmac + crypto/sha256 | HMAC-SHA256 质询-响应认证 |
| **TLS** | crypto/tls (标准库) | TLS 1.2+，支持 SNI 多证书 |
| **Web 控制台** | net/http + embed | Go 1.16+ 内嵌资源，零外部依赖前端 |
| **CLI** | flag (标准库) | 命令行参数解析 |
| **测试** | testing + race detector | 48 个测试，`go test -race` 通过 |

### 外部依赖

```
github.com/hashicorp/yamux    v0.1.2   # 连接多路复用
github.com/songgao/water      v0.0.0   # TUN 设备抽象
golang.org/x/sys              v0.46.0  # Windows 系统调用（传递依赖）
```

### 不依赖

- 无 C 代码（纯 Go，交叉编译简单）
- 无数据库（状态全在内存）
- 无配置文件（仅命令行参数）
- 无第三方 Web 框架/CSS 库/JS 库

---

## 协议设计

### 帧格式

所有控制消息使用 4 字节定长头部：

```
+--------+--------+--------+--------+--------+--------+
|  Type  |              Payload Length                |
| (1 B)  |              (3 B, big-endian)             |
+--------+--------+--------+--------+--------+--------+
|                  Payload (0 ~ 16MB)                  |
+--------+--------+--------+--------+--------+--------+
```

最大 payload 为 16,777,215 字节（24 位上限 - 1）。

### 帧类型

| 阶段 | 帧 | 方向 | 说明 |
|------|-----|------|------|
| 握手 | `FrameHello` (0x00) | C→S | 协议版本 + 功能标记 |
| 握手 | `FrameHelloAck` (0x01) | S→C | 分配 ClientID |
| 认证 | `FrameAuthChallenge` (0x02) | S→C | 32 字节随机挑战码 |
| 认证 | `FrameAuthResponse` (0x03) | C→S | HMAC-SHA256(挑战码, 密码) |
| 认证 | `FrameAuthResult` (0x04) | S→C | 0=通过 1=失败 |
| 注册 | `FrameRegister` (0x10) | C→S | 角色、协议、端口、槽位 |
| 注册 | `FrameRegisterAck` (0x11) | S→C | 分配的槽位和端口 |
| 注册 | `FrameDeregister` (0x12) | C→S | 主动注销 |
| 控制 | `FramePing` (0x30) | C→S | 心跳（30 秒间隔） |
| 控制 | `FramePong` (0x31) | S→C | 心跳响应 |
| 控制 | `FrameSlotUpdate` (0x32) | S→C | 槽位拓扑变更通知 |
| 控制 | `FrameError` (0x3F) | 双向 | 错误消息 |

### 数据流头

每个 yamux 数据流以 3 字节前缀开头：

```
+--------+--------+--------+
|   Slot (2 B)     | Flags  |
|   big-endian     | (1 B)  |
+--------+--------+--------+
```

- `Slot`：目标槽位编号 (0-65535)
- `Flags`：`0x01` = TCP 流，`0x02` = UDP 流（chunk 帧化），`0x00` = TUN 管道

### UDP Chunk 帧化

UDP 报文通过 yamux 可靠流传输时，使用 2 字节长度前缀保持报文边界：

```
+--------+--------+--------+--------+
|       Length (2 B, big-endian)     |
+--------+--------+--------+--------+
|            Payload                 |
+--------+--------+--------+--------+
```

长度 0 表示流结束（EOF）。

### 连接架构

```
crflc ──TCP/TLS──→ yamux Session ──→ crfls
                       │
         ┌─────────────┼─────────────┐
         │             │             │
    Stream 0      Stream N     Stream M
   (控制通道)    (TCP 数据)    (UDP 数据)
    帧协议        io.Copy      Chunk IO
```

yamux 将一条 TCP 连接复用为多条逻辑流。Stream 0 始终是控制通道，承载帧协议。后续 Stream 按需创建，每条对应一个 TCP 连接或 UDP 会话。

---

## 槽位模型

槽位是 crfl 的核心路由抽象。一个槽位连接一组 Forwarder 到**一个** Listener：

```
           slot[0]              slot[1]              slot[2]
       ┌──────────────┐    ┌──────────────┐    ┌──────────────┐
       │ Owner: L-A   │    │ Owner: L-B   │    │ Owner: L-C   │
       │ Peers: [F1]  │    │ Peers: []    │    │ Peers: [F2,F3]│
       └──────────────┘    └──────────────┘    └──────────────┘
```

- 每个槽位由**一个 Listener** 占用
- 多个 Forwarder 可以连接到同一槽位
- Forwarder 的数据被路由到该槽位的 Listener
- 服务端通过 `-n` 控制最大槽位数

### 端口映射

Listener 的端口列表与槽位索引对应：

```bash
crflc -l 7000,7010,7020,8000
# 槽位 0 → 端口 7000
# 槽位 1 → 端口 7010
# 槽位 2 → 端口 7020
# 槽位 3 → 端口 8000
# 槽位 4..N → 8001, 8002, ... (范围模式)
```

---

## 安装与构建

### 前置条件

- Go 1.21+（推荐 1.23+）
- Git

### 从源码构建

```bash
git clone https://github.com/Starwander-Scott/crfl-readme.git
cd crfl-readme
git checkout cyc_dev

# 设置国内代理（可选）
export GOPROXY=https://goproxy.cn,direct

# 构建
go build -o crfls ./cmd/crfls/
go build -o crflc ./cmd/crflc/

# 交叉编译（示例）
GOOS=linux GOARCH=amd64 go build -o crfls-linux ./cmd/crfls/
GOOS=darwin GOARCH=arm64 go build -o crfls-darwin ./cmd/crfls/
GOOS=windows GOARCH=amd64 go build -o crfls.exe ./cmd/crfls/
```

### 运行测试

```bash
go test ./... -count=1 -timeout=60s         # 全部测试
go test -race ./...                          # 竞争检测
go test -bench=. ./internal/protocol/        # 性能基准
```

---

## 使用指南

### 1. 基础 TCP 转发

**场景**：让机器 B 能通过 `localhost:8080` 访问机器 A 上的 HTTP 服务（端口 80）。

```bash
# 在公网 VPS 上启动服务端
crfls -p 3862

# 在机器 A 上（HTTP 服务所在机器）
crflc -s <VPS_IP> -p 3862 -f 80 -i 0

# 在机器 B 上（需要访问的机器）
crflc -s <VPS_IP> -p 3862 -l 8080 -i 0

# 现在 B 可以访问 http://localhost:8080，流量会中继到 A 的 80 端口
```

### 2. UDP 转发

**场景**：转发 DNS 查询（UDP 端口 53）。

```bash
# 服务端
crfls -p 3862

# 机器 A：转发 UDP 53
crflc -s <VPS_IP> -f 53 -u -i 0

# 机器 B：监听 UDP 5300
crflc -s <VPS_IP> -l 5300 -u -i 0

# B 上的 DNS 查询发往 localhost:5300 即转发到 A 的 53 端口
```

### 3. 协议限制

```bash
# 仅 TCP
crflc -s <VPS_IP> -f 80 -t -i 0     # 忽略 UDP 包
crflc -s <VPS_IP> -l 8080 -t -i 0   # 仅接收 TCP 流

# TCP 和 UDP 都支持（默认）
crflc -s <VPS_IP> -f 8080 -i 0       # 不加 -t/-u 即同时支持
```

### 4. 多槽位与固定端口

```bash
# 服务端允许多个 Listener
crfls -p 3862 -n 10

# 指定端口列表
crflc -s <VPS_IP> -l 7000,7010,7020,8000

# Forwarder 绑定到第 5 个槽位 (0-based)
crflc -s <VPS_IP> -f 80 -i 4
```

### 5. 密码认证

```bash
# 服务端设置密码
crfls -p 3862 -e "my-secret-password"

# 客户端携带相同密码
crflc -s <VPS_IP> -f 80 -e "my-secret-password"
```

### 6. TLS 加密

```bash
# 服务端：指定证书-私钥对（支持多域名 SNI）
crfls -p 3862 -s "/etc/letsencrypt/fullchain.pem:/etc/letsencrypt/privkey.pem"

# 客户端：使用域名 + --tls 标记
crflc -s example.com -p 3862 -l 8080 --tls
```

### 7. TUN 虚拟组网

**场景**：将多台 NAT 后的机器组成一个虚拟局域网，每台机器拥有独立虚拟 IP。

```bash
# 服务端启用 TUN 模式（需 root 权限）
sudo crfls -t -n 256

# 各客户端以 TUN 模式加入（需 root/管理员权限）
sudo crflc -s <VPS_IP> --tun-ip 192.168.1.0/24
# 第一个客户端分配到 192.168.1.2
# 第二个分配到 192.168.1.3
# 以此类推...

# 客户端之间可以通过虚拟 IP 直接通信
ping 192.168.1.3
```

### 8. Web 控制台

```bash
crfls -p 3862 -n 10 --web 8080
# 浏览器打开 http://127.0.0.1:8080
```

仪表盘提供：
- 运行时间、客户端数、活跃槽位数
- 实时流量统计（已中转字节数）
- 每个槽位的 owner 和 peer 详情
- 客户端列表（角色、协议、端口、来源 IP、心跳时间）
- 3 秒自动刷新

---

## 命令参考

### crfls — 服务端

```
用法: crfls [options]

  -p <port>       监听端口（默认: 3862）
  -n <num>        最大槽位数 / 最大 Listener 数（默认: 1）
  -t              启用 TUN 虚拟网卡模式
  -s <spec>       TLS 证书:私钥对，逗号分隔
                  格式: cert1.pem:key1.pem,cert2.pem:key2.pem
  -e <password>   设置认证密码（不设置则无认证）
  --web <port>    Web 控制台端口（默认: 0，即禁用）
```

### crflc — 客户端

```
用法: crflc [options]

  -s <address>    服务端地址（必需）
  -p <port>       服务端端口（默认: 3862）
  -f <port>       转发模式：本地端口（-f 与 -l 二选一）
  -l <ports>      监听模式：本地端口列表，逗号分隔
                  或 TUN IP 段（配合服务端 -t 使用）
  -t              仅 TCP
  -u              仅 UDP（默认同时支持 TCP 和 UDP）
  -i <index>      指定槽位（默认: 自动分配）
  -e <password>   认证密码
  --tls           启用 TLS 连接服务端
  --tun-ip <range> TUN 模式虚拟 IP 段（如 192.168.1.0/24）
```

---

## 项目结构

```
crfl-readme/
├── cmd/
│   ├── crfls/main.go              # 服务端入口
│   └── crflc/main.go              # 客户端入口
├── internal/
│   ├── protocol/                  # 自定义帧协议
│   │   ├── frame.go               #   帧类型、角色、协议常量
│   │   ├── codec.go               #   帧编解码 + Chunk IO
│   │   ├── message.go             #   各帧 Payload 构造/解析
│   │   ├── codec_test.go          #   帧编解码测试
│   │   ├── message_test.go        #   消息往返测试
│   │   └── codec_edge_test.go     #   边界场景 + Benchmark
│   ├── relay/                     # 核心中继逻辑
│   │   ├── server.go              #   服务端：连接管理 + 槽位路由 + 数据桥接
│   │   ├── client.go              #   客户端：握手 + 注册 + 转发/监听
│   │   ├── slot.go                #   槽位数据结构
│   │   ├── web.go                 #   Web 控制台 HTTP API
│   │   ├── dashboard.html         #   仪表盘前端页面
│   │   ├── slot_test.go           #   槽位单元测试
│   │   └── integration_test.go    #   端到端集成测试
│   ├── auth/                      # 密码认证
│   │   ├── auth.go                #   HMAC-SHA256 质询-响应
│   │   └── auth_test.go           #   认证测试
│   ├── tlsutil/                   # TLS 工具
│   │   ├── tls.go                 #   证书加载与配置
│   │   └── tls_test.go            #   证书解析测试
│   └── tunnel/                    # TUN 虚拟网卡
│       ├── tun.go                 #   跨平台抽象
│       ├── tun_linux.go           #   Linux (ip 命令)
│       ├── tun_darwin.go          #   macOS (ifconfig)
│       └── tun_windows.go         #   Windows (netsh)
├── go.mod
├── go.sum
├── .gitignore
├── LICENSE                        # MIT
├── README.md                      # 原始规格说明
└── DOCS.md                        # 本文档
```

### 统计

| 类别 | 数量 |
|------|------|
| 源文件 | 17 (.go) + 1 (.html) |
| 测试文件 | 6 |
| 测试用例 | 48 |
| 代码行数 | ~4,300 |
| 外部依赖 | 3 |

---

## 安全模型

### 认证流程

```
Client                          Server
   │                               │
   │──── FrameHello ──────────────→│  1. 发起连接，声明版本和能力
   │←── FrameHelloAck (clientID) ──│  2. 分配客户端 ID
   │                               │
   │←── FrameAuthChallenge ────────│  3. 发送 32 字节随机挑战码
   │──── FrameAuthResponse ───────→│  4. HMAC-SHA256(挑战码, 密码)
   │←── FrameAuthResult ──────────│  5. 验证结果
   │                               │
   │──── FrameRegister ───────────→│  6. 注册角色和端口
   │←── FrameRegisterAck ─────────│  7. 确认槽位分配
```

- 密码**不在网络上明文传输**
- 使用 `crypto/rand` 生成加密安全的随机挑战码
- 使用 `hmac.Equal` 进行**常数时间**比较，防止时序攻击
- 每次连接的挑战码是唯一的，防止重放攻击

### TLS

- 最低 TLS 1.2
- 服务端支持 SNI（Server Name Indication），可配置多个域名的证书
- 客户端使用系统 CA 证书池验证服务端

### 限制

- 最大帧 payload：16,777,215 字节（~16MB），防止内存耗尽
- yamux 自带流控和 keep-alive
- TCP 连接超时：10 秒（Dial 阶段）

---

## 协议兼容矩阵

| Forwarder | Listener | 结果 |
|-----------|----------|------|
| TCP only | TCP only | ✅ 连接建立 |
| UDP only | UDP only | ✅ 连接建立 |
| TCP+UDP | TCP+UDP | ✅ 连接建立 |
| TCP only | UDP only | ❌ 协议不匹配 |
| TCP only | TCP+UDP | ✅ 仅 TCP 转发 |
| UDP only | TCP+UDP | ✅ 仅 UDP 转发 |

---

## 性能特征

| 操作 | 吞吐量 | 延迟 |
|------|--------|------|
| 帧写入 | ~53M ops/s | 22.5 ns/op |
| 帧读取 | ~3.9M ops/s | 274.9 ns/op |
| Chunk 写入 | ~62M ops/s | 19.9 ns/op |
| Chunk 读取 | ~3.9M ops/s | 270.4 ns/op |

测试环境：Intel Core Ultra 9 275HX, Windows 11, Go 1.26

> 实际端到端吞吐量受限于网络带宽和服务端的转发能力，而非帧处理速度。

---

## 常见问题

**Q: 需要什么样的服务器？**
A: 最低配云服务器即可（1 核 1GB 内存）。crfls 只做数据中转，不涉及计算密集型操作。关注**带宽**而非 CPU。

**Q: 能否不经过服务端直接 P2P？**
A: 当前版本不支持 NAT 打洞，所有流量都经过服务端中继。未来可考虑类似 frp XTCP 的 NAT 穿透模式。

**Q: 一个 crfls 能承载多少客户端？**
A: 通过 `-n` 参数控制最大槽位数。每个槽位可连接多个 Forwarder。实际并发上限取决于服务器带宽和内存。

**Q: TUN 模式需要什么权限？**
A: 创建 TUN 设备需要 root（Linux）、管理员（Windows）或 sudo（macOS）。crflc TUN 模式同样需要这些权限。

**Q: 如何贡献代码？**
A: Fork 仓库 → 创建功能分支 → 提交 PR。确保 `go test ./... -race` 全部通过。
