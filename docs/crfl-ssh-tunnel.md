# 使用 crfl 实现远程 SSH 连接实验室电脑

## 场景

| 机器 | 系统 | 网络 | 备注 |
|------|------|------|------|
| 我的笔记本 | Windows 11 | 校园网/宿舍网 | 可能没有公网 IP |
| 实验室电脑 | Ubuntu | 校园内网 `192.168.55.255` | 无公网 IP，仅内网可达 |
| 阿里云服务器 | Ubuntu 24.04 | 公网 `101.132.144.77` | crfls 中转服务 |

**目标：** 在任何地方通过 `ssh oepr@127.0.0.1 -p 2222` 连上实验室电脑。

## 拓扑

```
我的笔记本 (Windows)              阿里云 (公网)                实验室电脑 (Ubuntu)
127.0.0.1:2222               101.132.144.77:3862             192.168.55.255
      │                              │                              │
crflc -f 2222 -t ────→  crfls -n 5  ←──── crflc -l 22 ────→ 127.0.0.1:22 (SSHD)
      │                              │                              │
      ═══════════════ SSH 会话通过 crfl 隧道传输 ═══════════════════
```

## 服务端配置（阿里云）

```bash
# 启动 crfls，允许 5 个槽位
crfls -p 3862 -n 5 &

# 防火墙放行 3862
# 阿里云控制台 → 轻量应用服务器 → 防火墙 → 添加 TCP 3862
```

## 实验室电脑配置

```bash
# 1. 安装 crflc
chmod +x ~/crflc
sudo mv ~/crflc /usr/local/bin/

# 2. 启动监听者（暴露本地 SSH 端口 22）
crflc -s 101.132.144.77 -p 3862 -l 22 &
```

### 设为开机自启

```bash
sudo tee /etc/systemd/system/crflc.service << 'EOF'
[Unit]
Description=crfl reverse SSH tunnel
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/local/bin/crflc -s 101.132.144.77 -p 3862 -l 22
Restart=always
RestartSec=5
User=oepr

[Install]
WantedBy=multi-user.target
EOF

sudo systemctl daemon-reload
sudo systemctl enable --now crflc
```

## 我的笔记本连接

```powershell
# 启动转发者（监听本地 2222，TCP only，指定槽位 0）
.\crflc.exe -s 101.132.144.77 -p 3862 -f 2222 -i 0 -t

# 另开终端，SSH 连接
ssh oepr@127.0.0.1 -p 2222
```

## 数据流向

```
1. ssh oepr@127.0.0.1:2222
   → 连接 crflc.exe 监听的本机 2222 端口

2. crflc.exe 通过 yamux 复用 TCP 连接
   → 将 SSH 数据写入 crfls 的 Slot 0

3. crfls 在 Slot 0 上查到实验室监听者
   → 将数据转发到实验室 crflc 的 yamux stream

4. 实验室 crflc 收到数据
   → 连接 127.0.0.1:22（本地 SSH 服务）
   → 完成 SSH 握手

5. 全双工数据透明传输
   → io.Copy 双向拷贝，SSH 会话正常运行
```

## 关键参数说明

| 参数 | 值 | 含义 |
|------|-----|------|
| `-s` | `101.132.144.77` | crfls 服务器地址 |
| `-p` | `3862` | crfls 监听端口 |
| `-l 22` | 实验室侧 | 监听者模式，转发到本地 22 端口 (SSH) |
| `-f 2222` | Windows 侧 | 转发者模式，监听本地 2222 端口 |
| `-i 0` | Windows 侧 | 指定使用 Slot 0，与实验室监听者配对 |
| `-t` | Windows 侧 | 仅 TCP 协议 |

## 故障排查

### crflc.exe 连接超时
检查阿里云轻量控制台防火墙是否放行 TCP 3862。

### forwarder 报 `invalid slot index: 65535`
未指定 `-i` 参数，加上 `-i 0`。

### forwarder 报 `bind: address already in use`
TCP 和 UDP 同时绑定同一端口冲突，加 `-t` 只启用 TCP。

### SSH 连接后无响应
检查实验室侧 crflc 是否在运行，以及 SSH 服务是否正常：
```bash
systemctl status sshd
```
