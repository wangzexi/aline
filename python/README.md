# aqiao（阿桥）

一座桥：用便宜的代理节点搭一条稳定的跨境 UDP 通道。

```
应用 / Tailscale
      ↓
WireGuard (aqiao0)
      ↓
relay.py ── 同时探测约 20 条路（代理节点 + 公网直连），挑最好的两条
      ↓
国内端  ⇄  国外端
```

## 做法

- 300 字节以内的小包永远两条路各发一份，先到的算数（WireGuard 的重放窗口负责去重）。
- 大包平时只走主路；主路一丢包就改成双发，连续 60 秒干净后恢复单发。
- 某条路没回应时自动换线；同一入口地址的节点不会配成一对。
- 国内端用 cake 限速，单发 3.5 Mbit、双发 2 Mbit（按 6 Mbit 上行设的）。

## 实测（2026-12-10 晚高峰，国内云主机 ⇄ 新加坡）

| | aqiao | 直接走 Tailscale |
|---|---|---|
| 丢包 | 0% | 15.6% |
| 延迟 p99 | 约 67 ms | 1468 ms |

两列来自同一时段的对比测试。当时是全部双发模式；改为自动模式后 TCP 上行从 1.9 提到 3.33 Mbit/s，延迟和丢包不变。

## 部署

两台 Linux，需要 root、WireGuard、python3、cake；国内端另需 [sing-box](https://github.com/SagerNet/sing-box)。

1. 两台都建 `/opt/aqiao`，放入 `relay.py` 和 `deploy/` 里的脚本。
2. 按 `deploy/config.example.env` 写 `config.env`。
3. 生成 WireGuard 密钥 `wg.key`（各一把）和共享的 `relay.key`（32 字节随机串，两端相同）。
4. 国内端生成节点列表：`AQIAO_SERVER=ip:port python3 nodes/mknodes.py 订阅文件 /opt/aqiao`
5. 先在国外端运行 `./up-server.sh`，再在国内端运行 `./up-client.sh`。
6. `./status.sh` 查看当前线路。

Tailscale 会自己发现并使用 `10.99.98.x`，隧道不通时自动退回公网。

## 还没做

- 开机自启
- 节点列表自动更新（`mknodes.py` 里的节点名单是写死的）
- 直连单独开一个端口，不再借用现有端口
- 两个以上节点

## 状态

仓库版本由实际运行的版本整理而来（地址、密钥改为配置项，改名 aqiao），整理后还没有在真机上部署过。
