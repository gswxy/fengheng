# 风衡 · FengHeng

> 飞牛 fnOS 上的服务器智能温控应用 —— 给 Dell PowerEdge R730xd + NVIDIA Tesla P40 的
> CPU/GPU 联合风扇调速：**凉快的时候安静，发热的时候聪明，出事的时候果断。**

![桌面端](docs/screenshots/desktop.png)

一台 R730xd 塞了被动散热的 Tesla P40 之后，戴尔原厂风扇控制有个致命盲区：
**iDRAC 看不到 P40 的温度**。显卡满载、CPU 却很凉时，原厂控制会把风扇压得很低，
P40 一路烧到 90°C+，直到 PCIe 总线报 Fatal Error、整机崩溃——这正是本项目的由来。

风衡自己读两颗 CPU 和 P40 的真实温度，**哪个部件更热就听哪个的**，联合决定风速；
任何异常（超温、传感器失效、驱动掉线、转速对不上、程序崩溃）都会立即触发保护。

## 功能一览

- 🌡 **分别监控两颗 Xeon 和 Tesla P40**（coretemp Package 温度 + nvidia-smi），
  GPU 未装 / 驱动异常 / 数据过期各自明确标注，绝不显示假的 0°C
- 🌪 **联合调速**：CPU1 / CPU2 / GPU / 进风口 / 硬盘各算各的需求，取最大者执行；
  升温秒响应，降温有迟滞（不会忽快忽慢），相同目标不重复发命令
- ⚡ **整机功耗与电费**：直接读 iDRAC 功率传感器，每天/每月用了多少度电、
  月底电费预估、电价可自定义（按 30 秒粒度精确积分，不是估的）
- 🛡 **十类故障保护 + 双重看门狗**：详见下文
- 🔍 **环境审计**：只读检查硬件状态，并扫描是否已有其他风扇控制软件在运行（避免互相打架）
- 📱 **手机 / 桌面自适应**，界面为普通用户设计，专业选项全部收进「高级设置」
- 💾 SQLite 存历史（400 天），24h / 7 天 / 30 天趋势，事件日志自动清理

![手机端](docs/screenshots/mobile.png)
![用电统计](docs/screenshots/power-cost.png)

## 安全设计（本项目最核心的部分）

**架构：最小权限三进程**

```
fengheng 主守护（普通用户权限，Web 界面 + 温控引擎 + 数据库）
    │  Unix socket · 白名单协议（无任意命令执行）
    ▼
fh-guard 特权助手（root，systemd 常驻，WatchdogSec 自愈）
    ├─ 唯一的 IPMI 读写通道（Dell OEM raw 0x30 命令，参数硬校验）
    └─ 独立看门狗：主守护心跳丢失 >25s → 自行把风扇拉满 100%
```

**保护动作分级**（关键设计决策）：

| 发生了什么 | 风衡做什么 | 为什么 |
|---|---|---|
| CPU 超温 / 风扇停转 / 转速对不上 | 先拉满风速，再交还戴尔原厂控制 | iDRAC 看得见 CPU，它的冗余逻辑更可靠 |
| **GPU 超温 / GPU 驱动失效 / 传感器失明** | **拉满风速并一直保持** | 原厂控制看不到 P40 —— 交还给它反而更危险 |
| 控制通道本身失效 | 尽力交还 + 明确显示"控制状态未知" | 无法确认动作生效时，绝不谎报安全 |

其他底线：首次接管必须在界面上由管理员明确确认；手动模式不可越过最低安全风速、
不可绕过高温保护、带超时自动归还；应用停止/升级/卸载时自动恢复原厂控制；
保护状态落盘持久化，重启不丢。

**如实说明**：软件无法覆盖整机断电、BMC 完全无响应等硬件级故障，本应用不承诺
"100% 防止硬件损坏"。

## 安装

面向飞牛 fnOS（Debian 基座，x86_64）：

1. 应用中心 → 手动安装 → 选择 `fengheng.fpk`（[Releases](../../releases) 下载）
2. 打开桌面「风衡」图标，按首页引导：安全检查 → 确认接管，两步完成
3. 完整使用说明见 [docs/使用说明.md](docs/使用说明.md)

依赖会自动处理：`ipmitool`（缺失时自动 apt 安装）、IPMI 内核模块、
NVIDIA 驱动（fnOS 应用中心的 Nvidia-Driver-580 即可）。

## 从源码构建

```bash
# 后端（Go ≥1.24，纯 Go 无 CGO）
cd backend && go test ./...
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o ../app/bin/fengheng ./cmd/fengheng
# … fh-guard、fh-audit 同理

# 前端（Node ≥18）
cd frontend && npm i && npm run build   # 产物输出到 ../app/ui

# 打包 FPK（fnpack）
fnpack build
```

## 项目结构

```
backend/   Go 后端：传感器采集 · 联合调速引擎 · 故障保护 · 看门狗 · SQLite · REST/SSE
frontend/  React + TypeScript 前端（Vite，零重型运行时依赖，手写 SVG 图表）
cmd/       fnOS 生命周期脚本（安装/升级/卸载/启停）
docs/      使用说明 · 测试报告 · 截图
```

测试：`go test ./...` 七个包全绿，含 13 个端到端模拟场景
（历史崩溃复现、第三方软件抢夺控制权、IPMI 失联、守护崩溃看门狗接管等），
详见 [docs/测试报告.md](docs/测试报告.md)。

## 作者

**gswxy** · 个人网站 [gswxy.com](https://gswxy.com)

写给所有把洋垃圾服务器塞进家里的普通人。欢迎 Issue / PR。

## 许可

[MIT](LICENSE) © gswxy
