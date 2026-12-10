# aline

A line：两台 Linux 之间的一根虚拟网线，线路差的时候也稳。

插上之后两头各多一个网口（`10.99.97.1` 和 `10.99.97.2`），互相能访问。它只做这一件事。

## 用法

两台机器用同一个 `aline` 程序。

在国外那台机器上：

```
sudo ./aline server
```

它会在当前目录生成 `aline.json`。记得在防火墙放行 UDP 47975（可用 `--port` 改）。

把 `aline.json` 拷到国内那台机器上（里面有密钥，当密码对待），然后：

```
sudo ./aline client aline.json
```

看状态、卸载：

```
sudo aline status
sudo aline remove
```

装好后开机自启。

## 配置文件

客户端的配置文件就这些：

```json
{
  "server": "203.0.113.5:47975",
  "key": "……",
  "outbounds": []
}
```

- `server`：服务器的公网地址。生成时自动查出来的（向 checkip.amazonaws.com 等网站查询），不对就改这里。
- `key`：两端共用的密钥。
- `outbounds`：可选的代理节点，当额外的路用。空着就只走公网直连。

安装后它在 `/etc/aline/config.json`，**改这个文件**几秒后自动生效，写错了就继续按原来的跑。

### 节点

`outbounds` 就是 sing-box 的格式，各协议的写法见 [sing-box 文档](https://sing-box.sagernet.org/configuration/outbound/)，`tag` 是显示的名字。

```json
"outbounds": [
  {"type": "anytls", "tag": "香港", "server": "hk.example.com", "server_port": 443,
   "password": "...", "tls": {"enabled": true}},
  {"type": "shadowsocks", "tag": "日本", "server": "jp.example.com", "server_port": 8388,
   "method": "aes-128-gcm", "password": "..."}
]
```

节点得支持转发 UDP，不支持 `detour`（链式代理）。aline 不解析订阅和分享链接，想跟着订阅更新，写个定时脚本改这一段即可。

## 原理

**小包走两条路，大包走最好的一条，哪条不行就换。**

- 600 字节以内的小包（敲键盘、请求、确认）两条路各发一份，先到的算数（WireGuard 自带去重）。一条路丢包或断掉，它们不受影响。
- 大包（传文件、视频）只走主路，省流量。主路丢包就换另一条当主路。
- 在用的两条路不发探测包，**靠数据本身测量**：每个包有编号，对方每隔一秒左右回一个回执，说收到了哪个、一共几个。回执优先搭在反向的数据上。由此知道延迟、丢包和排队。
- 备用的路挑 3 条当替补，每 30 秒探一次；其余的每 30 秒轮流抽一条。刚启动的 10 秒全部探一遍。
- 某条路 3.5 秒没回应就换掉。没有流量时几乎不发任何东西。
- 带宽不用设置：看你正在传的数据有没有排队，排队就放慢，跑满还不排队就加快。不发任何测速流量。

每个数据包只加 4 字节包头（类型、哪条路、编号）。回执和选路信息是另外签名的 25 字节，大约每秒带一次。

sing-box 和选路逻辑都编在同一个二进制里。系统需要自带 WireGuard 内核模块、`ip`；自动限速需要 `tc`。

和 Tailscale 一起用：两台机器都装了 Tailscale 的话，它会自己发现这根网线并走它，不通时退回公网。

## 编译和测试

```
make            # 生成 dist/aline-linux-amd64 和 arm64
make test
sudo test/e2e.sh dist/aline-linux-amd64 /path/to/sing-box
```

`e2e.sh` 在临时网络空间里模拟客户端、服务器和两个节点，验证断线切换、配置重载和清理。

## 实测（2026-12-10 深夜，国内云主机 ⇄ 新加坡，真实节点）

改名和换节点文件之前的版本：30 秒 300 个包零丢包，平均延迟 81 ms，进程占内存约 25 MB。还没做过晚高峰的长时间测试。

## 协议

GPL-3.0-or-later（因为链接了 sing-box）。
