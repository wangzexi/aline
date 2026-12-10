# aline

A line：两台 Linux 之间的一根虚拟网线，线路差的时候也稳。

插上之后两头各多一个网口（`10.99.97.1` 和 `10.99.97.2`），互相能访问。它只做这一件事。

## 用法

在国外那台机器上：

```
sudo ./aline server
```

它会打印一条带加入码的命令。在国内那台机器上运行它：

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

`nodes.txt` 里一行一个代理节点链接（`anytls://` 或 `vless://`），`#` 开头是注释。`#名字` 部分会显示在状态里。

```
anytls://密码@hk.example.com:443#香港
vless://uuid@sg.example.com:443?security=reality&sni=...&pbk=...&sid=...#新加坡
```

改完文件几秒后自动生效，写错了就继续用原来的。服务直接读这个文件，所以放在固定位置（比如 `/etc/aline/nodes.txt`）。不给 `--nodes` 就只走公网直连。

aline 不解析订阅。想跟着订阅更新，写个定时脚本生成这个文件即可。

### 常用选项

| 选项 | 用在 | 作用 |
|---|---|---|
| `--share-port 41641` | server | 防火墙没开新端口时，借用一个已经放行的 UDP 端口（比如 Tailscale 的） |
| `--public ip` | server | 手动指定公网地址（默认向 api.ipify.org 查询） |
| `--rate 6` | 两端 | 本机上行带宽（Mbit/s）。设了之后跑满时延迟也不会飙 |
| `--nodes 文件` | join | 节点列表 |

## 原理

- 国内端同时探测所有路（节点文件里的节点，最多 126 个，加公网直连），挑最好的两条。
- 300 字节以内的小包永远两条路各发一份，先到的算数（WireGuard 自带去重）。
- 大包平时只走主路；主路一丢包就改成双发，连续 60 秒干净后恢复。
- 某条路没回应就自动换掉。

sing-box 和选路逻辑都编在同一个二进制里。系统需要自带 WireGuard 内核模块、`ip`；`--rate` 需要 `tc`，`--share-port` 需要 `iptables`。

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

`python/` 是最早的 Python 原型，留作参照。

## 协议

GPL-3.0-or-later（因为链接了 sing-box）。
