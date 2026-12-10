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

- 国内端同时探测所有路（配置里的节点，最多 126 个，加公网直连），挑最好的两条。
- 300 字节以内的小包永远两条路各发一份，先到的算数（WireGuard 自带去重）。
- 大包平时只走主路；主路一丢包就改成双发，连续 60 秒干净后恢复。
- 某条路没回应就自动换掉。
- 带宽不用设置：看你正在传的数据有没有排队，排队就放慢，跑满还不排队就加快。这样传大文件时延迟也不会飙。不发任何测速流量。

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
