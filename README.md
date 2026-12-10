# aline

A line：两台 Linux 之间的一根虚拟网线，线路差的时候也稳。

插上之后两头各多一个网口（`10.99.97.1` 和 `10.99.97.2`），互相能访问。它只做这一件事。

## 用法

在国外那台机器上：

```
sudo ./aline server
```

它会打印一条带加入码的命令。记得在防火墙放行 UDP 47975（可用 `--port` 改）。在国内那台机器上运行它：

```
sudo ./aline join <加入码> --nodes nodes.txt
```

看状态、卸载：

```
sudo aline status
sudo aline remove
```

装好后开机自启。

### 节点

节点用来当额外的路。写在一个文本文件里，一行一个，`#` 开头是注释。每行是下面两种之一：

**分享链接**，支持 `vless` `vmess` `trojan` `ss` `anytls` `hysteria2`（或 `hy2`）`tuic` `socks5`：

```
anytls://密码@hk.example.com:443#香港
vless://uuid@sg.example.com:443?security=reality&sni=...&pbk=...&sid=...#新加坡
ss://base64(加密方式:密码)@jp.example.com:8388#日本
```

**sing-box 的 outbound**（一行一个 JSON），链接表达不了的配置用它，`tag` 是名字：

```
{"type":"trojan","tag":"美国","server":"us.example.com","server_port":443,"password":"...","tls":{"enabled":true}}
```

也可以直接给一个现成的 sing-box 配置文件，aline 只取里面的代理节点。

节点得支持转发 UDP。改完文件几秒后自动生效，写错了就继续用原来的。服务直接读这个文件，所以放在固定位置（比如 `/etc/aline/nodes.txt`）。不给 `--nodes` 就只走公网直连。

aline 不解析订阅。想跟着订阅更新，写个定时脚本生成这个文件即可。

### 常用选项

| 选项 | 用在 | 作用 |
|---|---|---|
| `--public ip` | server | 手动指定公网地址（默认向 api.ipify.org 查询） |
| `--nodes 文件` | join | 节点列表 |

## 原理

- 国内端同时探测所有路（节点文件里的节点，最多 126 个，加公网直连），挑最好的两条。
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

`e2e.sh` 在临时网络空间里模拟客户端、服务器和两个节点，验证断线切换、节点文件重载和清理。

## 实测（2026-12-10 深夜，国内云主机 ⇄ 新加坡，真实节点）

改名和换节点文件之前的版本：30 秒 300 个包零丢包，平均延迟 81 ms，进程占内存约 25 MB。还没做过晚高峰的长时间测试。

## 协议

GPL-3.0-or-later（因为链接了 sing-box）。
