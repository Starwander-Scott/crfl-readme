# 部署记录：踩过的坑

本文记录从零开始在阿里云轻量服务器上部署 crfl 并完成内网穿透测试的全过程。

## 1. 阿里云学生优惠券不抵扣特价商品

**现象：** 学生 300 元代金券在结算页面不生效，支付宝仍显示实付 ¥9.90。

**原因：** 阿里云学生券不能与活动特价商品叠加使用。¥9.90/月的轻量服务器是新人活动专享价，而代金券适用于标准价格产品的新购。

**解决：** 直接支付 ¥9.90。券留着以后买标准价格产品。

## 2. Windows PowerShell 不支持 `GOOS=linux` 语法

**现象：**
```powershell
PS> GOOS=linux GOARCH=amd64 go build -o crflc
GOOS=linux : 无法将"GOOS=linux"项识别为 cmdlet
```

**原因：** PowerShell 中环境变量用 `$env:GOOS="linux"` 而不是 `GOOS=linux`。

**解决：**
```powershell
$env:GOOS="linux"; $env:GOARCH="amd64"; go build -o crflc .\cmd\crflc\
```

## 3. 交叉编译后环境变量残留

**现象：** 交叉编译 Linux 版后，后续 `go build` 默认编译出 Linux 二进制。`crflc.exe` 在 Windows 上运行报"指定的可执行文件不是此操作系统平台的有效应用程序"。

**原因：** PowerShell 会话中 `$env:GOOS="linux"` 一直有效。

**解决：**
```powershell
$env:GOOS=""; $env:GOARCH=""; go build -o crflc.exe .\cmd\crflc\
# 或者直接开一个新 PowerShell 窗口
```

## 4. SCP 上传文件时 `Permission denied`

**现象：** 非交互式 SSH 环境下 `scp` 无法输入密码。

**解决：** 配置 SSH 公钥认证。注意 PowerShell 的 `>>` 和 `<` 重定向语法与 bash 不同：

```powershell
# 错误写法（PowerShell 会截断 >>）
type id_rsa.pub | ssh root@IP "cat >> ~/.ssh/authorized_keys"

# 正确写法
Get-Content $env:USERPROFILE\.ssh\id_rsa.pub | ssh root@IP "cat - >> ~/.ssh/authorized_keys"
```

服务器端还需确保：
```bash
chmod 700 ~/.ssh
chmod 600 ~/.ssh/authorized_keys
```

## 5. 阿里云轻量防火墙阻挡 3862 端口

**现象：** `crflc.exe` 连接超时：`dial tcp: i/o timeout`。

**原因：** 阿里云轻量服务器有两层防火墙：
- 系统层（ufw/iptables）：默认放行
- **云控制台防火墙**：默认只放开 22/80/443，不包含自定义端口

**解决：** 阿里云控制台 → 轻量应用服务器 → 防火墙 → 添加规则 → TCP 3862，来源 0.0.0.0/0。

## 6. crflc forwarder 模式下 TCP/UDP 同时抢同一端口

**现象：**
```
forwarder (udp) listening on :9090
forwarder tcp listen :9090: bind: address already in use
```

**原因：** 不使用 `-t` 或 `-u` 时，crflc 默认尝试同时监听 TCP 和 UDP。同一个端口号无法同时绑定两种协议到同一个 socket。

**解决：** 只需要 TCP 转发时加 `-t` 参数：
```powershell
.\crflc.exe -s x.x.x.x -p 3862 -f 9090 -i 0 -t
```

## 7. forwarder 必须指定 `-i` 槽位

**现象：** forwarder 注册时报 `invalid slot index: 65535`。

**原因：** `-i` 默认值为 `-1`（0xFFFF），表示"自动分配"。但 forwarder 必须指定一个存在的 slot 才能与对应监听者配对。

**解决：** 加 `-i 0` 指定槽位。

## 8. 远程传文件到内网机器的"鸡生蛋"问题

**现象：** 需要 SSH 到实验室机器装 crflc，但正是因为连不上才需要装 crflc。

**解决：** 趁肉身在实验室时一次性配置好 systemd 服务，或者通过微信/网盘等传文件。
