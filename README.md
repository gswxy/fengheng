# 风衡 · FengHeng

飞牛 fnOS 风扇智能管理 —— 凉快时安静，发热时提速，出事时拉满保护硬件。

![首页](docs/screenshots/home.png)

戴尔原厂控制**看不到 Tesla P40 的温度**：显卡满载、CPU 很凉时，原厂会把风扇压低，
P40 能一路烧到 90°C+ 直到死机。风衡直接读 CPU 和显卡的真实温度，谁热听谁的。

## 安装

1. [Releases](../../releases) 下载 `fengheng-x.x.x.fpk`
2. 应用中心 → 手动安装 → 选文件
3. 打开风衡 → 「开始检查」→「交给我管」

升级 = 重复上面三步。**别先卸载**（会丢设置）。

## 怎么用

- **平时**：不用管，右上角「智能调节中」亮着就是它在干活
- **嫌吵**：风扇卡 →「调速设置」→「🍃 静音推荐」→ 保存；或拖低「最低转速」（别低于 18%）
- **固定风速**：切「手动」，拖滑块，应用。高温保护照常生效
- **电价**：「电价设置」选档保存。内置贵州居民阶梯（0.4556 / 0.5056 / 0.7556 元/度），
  改档不改历史账，每年 1 月 1 日自动回一档；其他省份选「自定义」
- **看趋势**：点 CPU / P40 卡片，展开温度曲线

![温度趋势](docs/screenshots/trend.png)

## 红色警告 = 风扇已拉满在保护硬件

- 多数情况几秒到一分钟自动恢复，不用管
- 温度类：查房间温度、风口遮挡、显卡负载，降温后点「恢复正常」
- 「≡ 日志」里有完整记录

## 常见问题

- **风扇没立刻降？** 降温是逐步的（防忽快忽慢），等一两分钟
- **开机风扇狂转？** 自检 + 接管前的正常现象
- **界面没更新？** 关窗重开，或刷新飞牛页面
- **卸载会怎样？** 自动还原厂控制，设置清空

## 换别的服务器

不能直接装——传感器名、风扇命令、电价都按 R730xd + P40 + 贵州写死。
把下面的模板改成你的情况，发给 AI 助手（ZCode / Claude Code 等）：

```text
请把 GitHub 仓库 gswxy/fengheng（飞牛 fnOS 风扇温控，原作者机器为
Dell R730xd + Tesla P40）适配到我的服务器并部署。

我的硬件：
- 机型：Dell R720xd，单颗 E5-2680 v4，无独显
- 系统：飞牛 fnOS（Debian 12），ipmitool 可用
- 我在湖南省，电价按湖南居民阶梯设置
- 偏好：CPU 75°C 以内、夜间尽量安静，保护线 85°C

要求：
1. 先用 ipmitool -c sdr 列出我机器的真实传感器，替换代码里写死的
   传感器名（Fan1 RPM / Inlet Temp / Temp 等）
2. 无独显：gpuExpected 设 false，确认 nvidia-smi 路径全部安全降级
3. 风扇控制先实测再写代码：raw 0x30 0x30 0x01 0x00 进手动 →
   raw 0x30 0x30 0x02 0xff 0x2c 设 45% → 读回 RPM 确认生效；
   不生效就停下来告诉我，不要硬编
4. 电价：查我省份居民阶梯标准，替换 cfg.go 的 TierPrices 和界面文案
5. tools/build-fpk.sh 打包 → appcenter-cli install-fpk + install-local
   安装 → 实际观察一天温度与转速，无异常再交付
```

底线：先读真实硬件再改代码；改完实际运行观察。

## 怎么保护硬件

- 特权小助手 fh-guard 只认固定几条命令，没有任意执行口子
- 主程序卡死 25 秒内，小助手自动拉满风扇
- 显卡故障拉满保持（原厂看不见 P40）；CPU 故障交还原厂；拿不准就标「状态未知」

## 自己打包

```bash
cd backend && go test ./... && bash ../tools/build-fpk.sh   # Go ≥1.24 + Node ≥18
```

装到 NAS 要两连（`install-fpk` 只暂存不落盘）：

```bash
sudo appcenter-cli install-fpk   ./fengheng-x.y.z.fpk
sudo appcenter-cli install-local -d /vol2/appcenter-downloads/fengheng-x.y.z-tpk
# install-local 会重置设置，装完重设曲线和电价档
```

## 作者

**gswxy** · [gswxy.com](https://gswxy.com) — 写给所有把洋垃圾服务器塞进家里的人。

[MIT](LICENSE) © gswxy
