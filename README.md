# aqiao（阿桥）

两台 Linux 之间的一根虚拟网线，线路差的时候也稳。

插上之后两头各多一个网口（`10.99.97.1` 和 `10.99.97.2`），互相能访问。它只做这一件事。

## 用法

在国外那台机器上：

```
sudo ./aqiao server
```

它会打印一条带加入码的命令。在国内那台机器上运行它，并加上你的代理订阅：

```
sudo ./aqiao join <加入码> --sub <订阅链接>
```

看状态、卸载：

```
sudo aqiao status
sudo aqiao remove
```

装好后开机自启。订阅每天自动更新。

### 常用选项

| 选项 | 用在 | 作用 |
|---|---|---|
| `--share-port 41641` | server | 防火墙没开新端口时，借用一个已经放行的 UDP 端口（比如 Tailscale 的） |
| `--public ip` | server | 手动指定公网地址（默认向 api.ipify.org 查询） |
| `--rate 6` | 两端 | 本机上行带宽（Mbit/s）。设了之后跑满时延迟也不会飙 |
| `--filter 正则` | join | 按名字挑节点，默认香港、新加坡、日本、台湾 |

## 原理

- 国内端同时探测很多条路（订阅里最多 64 个节点，加公网直连），挑最好的两条。
- 300 字节以内的小包永远两条路各发一份，先到的算数（WireGuard 自带去重）。
- 大包平时只走主路；主路一丢包就改成双发，连续 60 秒干净后恢复。
- 某条路没回应就自动换掉。

sing-box 和选路逻辑都编在同一个二进制里。系统需要自带 WireGuard 内核模块、`ip`；`--rate` 需要 `tc`，`--share-port` 需要 `iptables`。

和 Tailscale 一起用：两台机器都装了 Tailscale 的话，它会自己发现这根网线并走它，不通时退回公网。

## 编译和测试

```
make            # 生成 dist/aqiao-linux-amd64 和 arm64
make test
sudo test/e2e.sh dist/aqiao-linux-amd64 /path/to/sing-box
```

`e2e.sh` 在临时网络空间里模拟客户端、服务器和两个节点，验证断线切换和清理。

## 实测（2026-12-10 深夜，国内云主机 ⇄ 新加坡，真实节点）

30 秒 300 个包零丢包，平均延迟 81 ms，进程占内存约 25 MB。还没做过晚高峰的长时间测试。

`python/` 是最早的 Python 原型，留作参照。

## 协议

GPL-3.0-or-later（因为链接了 sing-box）。
