# crfl 技术剖析

> 5 个子 agent 并行分析整个项目后生成的完整技术文档。

---

## 一、技术栈总览

### 语言与运行时

| 项目 | 说明 |
|------|------|
| Go 1.26.4 | 项目语言，Go module `github.com/cwlnf/crfl` |
| 标准库包 | 24 个标准库包（`net`、`crypto/tls`、`crypto/hmac`、`sync`、`io`、`encoding/binary` 等） |

### 外部依赖（仅 2 个）

| 库 | 版本 | 用途 | 谁在用 |
|---|------|------|--------|
| `github.com/hashicorp/yamux` | v0.1.2 | TCP 连接多路复用 | `server.go`、`client.go` |
| `github.com/songgao/water` | v0.0.0-20200317203138 | TUN 虚拟网卡创建 | `tun_linux.go`、`tun_windows.go`、`tun_darwin.go` |

**传递依赖仅 1 个**：`golang.org/x/sys`（water 的底层系统调用依赖），依赖树深度为 2。

---

## 二、项目结构（14 个源文件）

```
crfl/
├── cmd/
│   ├── crfls/main.go          # 服务端入口（70行），解析 -p/-n/-e/-s(TLS)/-t(TUN)/-web 标志
│   └── crflc/main.go          # 客户端入口（68行），解析 -s/-p/-f/-l/-t/-u/-i/-e/--tls/--tun-ip
├── internal/
│   ├── protocol/              # 自定义二进制协议（纯手写，零外部依赖）
│   │   ├── frame.go           #   帧类型常量、角色、ProtoFilter、DataHeader 定义
│   │   ├── codec.go           #   帧编解码器 + UDP Chunk IO + DataHeader 读写
│   │   └── message.go         #   11 种消息的 Encode/Decode（Hello/Auth/Register/Ping/Error...）
│   ├── auth/auth.go           # HMAC-SHA256 挑战-应答认证（55行，纯 crypto 标准库）
│   ├── relay/                 # 核心中继逻辑（约 1450 行，项目主体）
│   │   ├── slot.go            #   Slot 数据结构（虚拟房间，Owner/Peer 管理）
│   │   ├── server.go          #   crfls 服务端：Accept → yamux → 握手 → 注册 → 路由 → bridge → 清理
│   │   ├── client.go          #   crflc 客户端：Dial → yamux → 握手 → 注册 → Forward/Listen → 心跳 → 重连
│   │   └── web.go             #   Web 控制台 + 内嵌 dashboard.html + REST API
│   ├── tlsutil/tls.go         # TLS：ParseCertSpec、ServerConfig(SNI多证书)、ClientConfig
│   └── tunnel/                # TUN 虚拟网卡跨平台适配
│       ├── tun.go             #   共用的 TUNDevice 抽象 + IP 分配/释放
│       ├── tun_linux.go       #   //go:build linux —— ip addr/ip link
│       ├── tun_windows.go     #   //go:build windows —— netsh
│       └── tun_darwin.go      #   //go:build darwin —— ifconfig
└── docs/
    ├── issues.md              # 部署踩坑记录（8 个坑）
    └── crfl-ssh-tunnel.md     # SSH 穿透指南
```

### 层级依赖图

```
cmd/crflc ──┐                            cmd/crfls ──┐
             │                                        │
             ├── internal/relay/client.go             ├── internal/relay/server.go
             │                                        │
             └── internal/relay/... ───┐              │
                                       │              │
                  ┌────────────────────┘              │
                  │                                   │
     ┌────────────┼─────────────┬───────────┐        │
     │            │             │           │        │
  protocol/    auth/       tlsutil/    tunnel/   yamux
  (零外部依赖)  (crypto)    (crypto/tls) (water)  (多路复用)
```

所有箭头都是单向的，没有循环依赖。

---

## 三、自定义二进制协议（纯手写）

### 帧格式

```
每帧 = [1B 类型][3B 载荷长度（大端序）][N 字节载荷]
最大载荷: 16 MB (2^24 - 1)
```

### 码流 Codec（`codec.go`）

`ReadFrame` 流程：
1. `io.ReadFull` 读恰好 4 字节头部
2. 手动解析 3 字节大端长度：`(b1<<16) | (b2<<8) | b3`
3. 拒绝超过 16MB 的帧 → 防 DoS
4. `io.ReadFull` 读取恰好 `payloadLen` 字节

`WriteFrame` 用 `sync.Mutex` 保护并发写入——多个 goroutine 可能同时向 stream 0 写帧，互斥锁确保帧不会交错。

### 控制消息类型（11 种）

**握手阶段（0x00-0x0F）**

| 帧类型 | 值 | 方向 | 载荷布局 |
|--------|-----|------|---------|
| `FrameHello` | 0x00 | 客户端→服务端 | `[Version:1B][Flags:1B][Reserved:2B]` |
| `FrameHelloAck` | 0x01 | 服务端→客户端 | `[ClientID:4B]`（大端 uint32） |
| `FrameAuthChallenge` | 0x02 | 服务端→客户端 | 32 字节随机数 |
| `FrameAuthResponse` | 0x03 | 客户端→服务端 | 32 字节 HMAC-SHA256 |
| `FrameAuthResult` | 0x04 | 服务端→客户端 | `[0x00=OK / 0x01=失败]` |

**注册阶段（0x10-0x1F）**

| 帧类型 | 值 | 方向 | 载荷布局 |
|--------|-----|------|---------|
| `FrameRegister` | 0x10 | 客户端→服务端 | `[Role:1B][Proto:1B][SlotIdx:2B][PortCnt:1B][Ports:N×2B]` |
| `FrameRegisterAck` | 0x11 | 服务端→客户端 | `[Slot:2B][PortCnt:1B][Ports:N×2B][VIPLen:1B][VIP]` |
| `FrameDeregister` | 0x12 | 客户端→服务端 | 无载荷 |

**控制消息（0x30-0x3F）**

| 帧类型 | 值 | 方向 |
|--------|-----|------|
| `FramePing` | 0x30 | 双向（心跳） |
| `FramePong` | 0x31 | 双向 |
| `FrameSlotUpdate` | 0x32 | 服务端→客户端（7 字节固定载荷） |
| `FrameError` | 0x3F | 双向（UTF-8 错误消息） |

### 数据流头（DataHeader）

每条 yamux 数据流前 3 字节：

```
[2B 槽位号（大端 uint16）][1B 标志]
   FlagDataTCP = 0x01
   FlagDataUDP = 0x02
```

### UDP Chunk 协议

UDP 数据报在 yamux 流上需要保留边界，使用 2 字节长度前缀：

```
[2B 大端长度][N 字节数据]
```

零长度 chunk = EOF 信号（用于优雅关闭流）。

---

## 四、核心中继逻辑

### Slot（槽位）—— 核心路由原语

```go
type Slot struct {
    Index int
    Owner *ClientSession      // 监听者（唯一）
    Peers []*ClientSession    // 转发者们（多个）
    mu    sync.RWMutex
}
```

**设计规则**：每个 Slot 最多 1 个 Owner（监听者），0 到多个 Peer（转发者）。数据流方向：
- Forwarder → Listener：转发者发数据，路由到该槽位的监听者
- Listener → Forwarders：监听者发数据，扇出给该槽位的所有转发者

**协议兼容性判断**：用 `ProtoFilter` 位掩码的位与运算：
```
ProtoTCP(0x01) & ProtoBoth(0x03) = 0x01 ≠ 0 → 兼容 ✅
ProtoTCP(0x01) & ProtoUDP(0x02) = 0x00 = 0 → 不兼容 ❌
```

### 完整连接生命周期

```
阶段 1: TCP 拨号 + yamux 设置
  Client: dial("tcp", serverAddr)  →  yamux.Client()
  Server: net.Listen()  →  yamux.Server()

阶段 2: 握手 (Hello / HelloAck)
  Client → FrameHello{Version, Flags}
  Client ← FrameHelloAck{ClientID}

阶段 3: 认证（可选）
  Client ← FrameAuthChallenge(32 字节随机数)
  Client → FrameAuthResponse(HMAC-SHA256)
  Client ← FrameAuthResult(OK/FAIL)

阶段 4: 注册
  Client → FrameRegister{Role, Proto, SlotIndex, Ports}
  Client ← FrameRegisterAck{Slot, Ports, VirtualIP}

阶段 5: 数据面启动
  Forwarder: 监听本地端口，每连接 → 新 yamux stream → 写 DataHeader → bridge
  Listener:  等待 crfls 推送 yamux stream → 读 DataHeader → Dial 本地端口 → bridge

阶段 6: 控制循环
  心跳: Client 每 30s 发 Ping，Server 回 Pong
  重连: 心跳失败 → signalReconnect() → 指数退避重试 (1s→30s)
```

### 数据桥接

```go
func bridge(a, b net.Conn) {
    done := make(chan struct{}, 2)
    go func() { io.Copy(a, b); done <- struct{}{} }()  // a ← b
    go func() { io.Copy(b, a); done <- struct{}{} }()  // b ← a
    <-done        // 任一方关闭，退出
    a.Close()     // 关闭双方
    b.Close()
}
```

两路 goroutine 同时 `io.Copy`，channel 做 barrier——任何方向断开就清理整个桥。

服务端还用了 `countedBridge` 变体——在 `io.Copy` 外面套一个 `writeCounter`，用 `atomic.Uint64` 原子累加字节数，Web 控制台实时显示。

### 端口映射 (`portForSlot`)

```go
func (c *Client) portForSlot(slot int) int {
    if len(assignedPorts) == 1 {
        return assignedPorts[0]        // 单端口：直接返回，忽略槽位号
    }
    if slot < len(assignedPorts) {
        return assignedPorts[slot]     // 多端口：槽位号做列表索引
    }
    // Range 模式：以最后一个端口为基础递增
    base := assignedPorts[len(assignedPorts)-1]
    return base + (slot + 1 - len(assignedPorts))
}
```

**曾有的 Bug**：单端口监听者在非 0 槽位上错误地走了 Range 分支，导致连接到错误端口、跨槽位数据串扰。修复后加了 `len == 1` 的分支。

---

## 五、认证与安全

### HMAC-SHA256 挑战-应答（`auth.go`）

```
Server: challenge = crypto/rand.Read(32)  →  发给 Client
Client: response = HMAC-SHA256(challenge, password)  →  发给 Server
Server: expected = 自己用同样方式计算 HMAC
        hmac.Equal(expected, response)  →  常数时间比较
```

**安全特性**：
- 密码从不出现在网络传输中
- 每次 challenge 随机，防止重放攻击
- `hmac.Equal` 做常数时间比较，防御时序侧信道攻击

### TLS（`tlsutil/tls.go`）

**证书格式**：`cert1.pem:key1.pem,cert2.pem:key2.pem`（逗号分隔，冒号分隔证书和私钥）

**SNI 多证书支持**：
```go
GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
    if c, ok := nameToCert[hello.ServerName]; ok {
        return c, nil   // 根据客户端请求的域名选证书
    }
    return &certs[0], nil  // 未匹配用默认证书
}
```

**TLS 集成位置**：在 TCP 层和 yamux 层之间，换一个 Listener/Dialer 就能切换明/密文：

```go
// 明文
ln, err = net.Listen("tcp", addr)

// 加密 —— 上层 yamux 感知不到区别
ln, err = tls.Listen("tcp", addr, tlsConfig)
```

---

## 六、跨平台 TUN 模块

### 平台隔离策略

用 **build tag + 接口抽象** 实现三层平台适配：

```
tun.go (共用) ──→ readWriteCloser 接口
    │
    ├── tun_linux.go   //go:build linux   → ip addr / ip link
    ├── tun_windows.go //go:build windows → netsh
    └── tun_darwin.go  //go:build darwin  → ifconfig
```

### 每平台三个函数

| 函数 | Linux | Windows | macOS |
|------|-------|---------|-------|
| `openTUN()` | `water.New(cfg)` cfg.Name | `water.New(cfg)` cfg.InterfaceName | `water.New(cfg)` cfg.Name |
| `setupPlatform()` | `ip addr add`、`ip link set up`、`ip link set mtu` | `netsh interface ip set address`、`netsh interface ipv4 set subinterface` | `ifconfig name inet addr netmask mask up`、`ifconfig name mtu mtu` |
| `waterOffset()` | 0 | 0 | **4** (macOS utun 设备在 IP 包前加 4 字节 AF_INET 头) |

### 虚拟 IP 分配

`AllocateIP(slotIndex)` 从子网 .2 到 .254 扫描，分配第一个未使用的 IP。`.1` 预留给服务器自身，`.0` 是网络地址，`.255` 是广播地址。

---

## 七、哪些是手写的、哪些是库封装的

| 模块 | 类别 | 说明 |
|------|------|------|
| **`protocol/`** | 纯手写 | 自定义二进制协议，帧编解码、11 种消息序列化、DataHeader、UDP Chunk 协议——全部从零手写，零外部依赖 |
| **`auth/`** | 纯手写 | HMAC-SHA256 挑战-应答在 crypto 标准库之上手写实现 |
| **`tlsutil/`** | 标准库封装 | 在 `crypto/tls` + `crypto/x509` 之上薄封装，加了 CertSpec 解析和 SNI 多证书路由 |
| **`relay/`** | 围绕 yamux 封装 + 手写核心 | yamux 只做多路复用（一条 TCP 连接 → 多条流）。Slot 路由、控制循环、注册/注销、数据桥接、心跳、指数退避重连、Web 控制台、REST API —— 全部手写 |
| **`tunnel/`** | 围绕 water 封装 + 手写核心 | water 只做设备创建（`water.New(cfg)` 一行）。IP 分配/释放/查找、IP 包解析（手动读 IPv4 头）、数据包缓冲、跨平台网络命令 —— 全部手写 |
| **`cmd/`** | 薄入口点 | flag 解析 + 配置组装 + 信号处理 |

**结论**：~90% 代码手写。两个外部库（yamux + water）覆盖了两个底层基础设施点，其余全部是 crfl 自己的业务逻辑。

---

## 八、我们修复的 Bug

| Bug | 位置 | 现象 | 修复 |
|-----|------|------|------|
| heartbeat nil panic | `client.go:555` | 断线重连时 `crflc.exe` nil pointer dereference 崩溃 | `heartbeat()` 加 `if c.codec == nil { return }` |
| portForSlot 路由错误 | `client.go:534` | 单端口监听者在非 0 槽位上连到错误端口，导致跨槽位数据串扰 | 加 `if len == 1 { return ports[0] }` 分支 |

---

## 九、并发安全

| 原语 | 位置 | 保护内容 |
|------|------|---------|
| `sync.RWMutex` (Server.mu) | server.go | clients 映射、slots 切片、tunPipes |
| `sync.RWMutex` (Slot.mu) | slot.go | Owner、Peers |
| `sync.Mutex` (Codec.writeMu) | codec.go | 控制流并发写入 |
| `sync.Mutex` (TUNDevice.mu) | tun.go | assignedIPs 映射 |
| `sync.Mutex` (Client.udpStreamsMu) | client.go | UDP 多路复用流 |
| `atomic.Uint32` (Server.nextID) | server.go | 客户端 ID 自增 |
| `atomic.Uint64` (Server.bytesRelayed) | server.go | 字节计数 |
| `atomic.Int64` (Server.activeConns) | server.go | 活跃连接数 |
| channel buffer=1 (Client.reconnectCh) | client.go | 防止重连风暴 |

---

## 十、项目规模统计

| 指标 | 数值 |
|------|------|
| Go 源文件 | 14 个 |
| Go 代码总行数 | ~4300 行 |
| 测试文件 | 7 个 |
| 外部 Go 依赖 | 2 个 |
| 传递依赖深度 | 2 层 |
| 手写代码比例 | ~90% |
| 标准库包使用 | 24 个 |
| 哨兵错误变量 | 5 个 |
| 控制帧类型 | 11 种 |
