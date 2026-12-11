# aline

A line：两台 Linux 之间的一根虚拟网线，线路差的时候也稳。

插上之后两头各多一个网口（`10.99.97.1` 和 `10.99.97.2`），互相能访问。它只做这一件事。

## 用法

两台机器用同一个 `aline` 程序。从 [Releases](https://github.com/wangzexi/aline/releases) 下载（ARM 机器把 `amd64` 换成 `arm64`）：

```
curl -Lo aline https://github.com/wangzexi/aline/releases/latest/download/aline-linux-amd64
chmod +x aline
```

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

安装后它在 `/etc/aline/config.json`，**改这个文件**几秒后自动生效，写错了就继续按原来的跑。增删节点**不断线**：没变的节点原样保留，正在用的节点被删掉时，先换到别的路上再断开它。（改 `server` 或 `key` 会重连。）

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

最多 255 个节点。直接给全量列表就行，不用事先筛：它只连着其中几个，剩下的轮流试用。节点得支持转发 UDP，不支持 `detour`（链式代理）。aline 不解析订阅和分享链接，想跟着订阅更新，写个定时脚本改这一段即可。

## 原理

**连三条路，各打一个分。最好的发全部；另外两条轮流抄送、顺便被测；定期换掉最差的。**

- 所有包都走分最好的那条。600 字节以内的小包（敲键盘、请求、确认）再抄一份，在另外两条之间轮着发，先到的算数（WireGuard 自带去重）。一条路丢包或断掉，它们不受影响。大包每 20 个抄一个，只为了在传大文件时也能测到另外两条。
- 分数就是“一个包在这条路上要花多少毫秒”：到了记往返时间，丢了记 1000，取移动平均。越低越好。
- 另一条路的分好出两成以上（至少 10 分）就换它当第一，最多 30 秒换一次。第一条没回应时不等，2.5 秒就换。
- 三条都测够了（有流量时大约二十秒），就把最差的换掉，从节点列表里随机抽一个新的，不断找更好的。不回应的随时换掉。节点再多开销也一样。
- 测量**靠数据本身**：每个包有编号，对方每隔一秒左右回一个回执，说收到了哪个、一共几个，顺带说它发过来的丢了多少。回执优先搭在反向的数据上。只有数据测不到的地方才补几个探测包。
- 流量少，节点就换得慢；没有流量时几乎不发任何东西。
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

推送 `v*` 标签后 GitHub Actions 自动构建并发布，只保留最近三个版本。

## 实测

2026-12-11，国内云主机 ⇄ 新加坡，135 个真实节点：内存约 30 MB，延迟 64 ms，ping 零丢包，下载约 10 Mbit/s。刚换上节点时先用到的比较一般（190 ms），十几分钟后自己换到了好的。还没做过晚高峰的长时间测试。

## 协议

[GPL-3.0-or-later](LICENSE)（因为链接了 sing-box）。
