// 与后端 internal/app、internal/model 对应的类型。

export type Mode = 'monitor' | 'auto' | 'manual' | 'dell' | 'protection';
export type SensorState = 'ok' | 'absent' | 'fail' | 'unsupported' | 'stale';
export type Health = 'ok' | 'warn' | 'critical' | 'unknown';

export interface Reading {
  state: SensorState;
  value: number;
  util: number;
  updatedAt: number;
  source?: string;
  lastErr?: string;
}

export interface GPUInfo {
  state: SensorState;
  name?: string;
  tempC: number;
  util: number;
  memUsedMB: number;
  memTotalMB: number;
  powerW: number;
  driverVersion?: string;
  updatedAt: number;
  lastErr?: string;
}

export interface FanReading {
  name: string;
  rpm: number;
  state: SensorState;
}

export interface DiskTemp {
  device: string;
  model?: string;
  tempC: number;
  state: SensorState;
}

export interface Snapshot {
  t: number;
  cpu1: Reading;
  cpu2: Reading;
  gpu: GPUInfo;
  inlet: Reading;
  exhaust: Reading;
  powerW: number;
  fans: FanReading[];
  disks?: DiskTemp[];
  guardOk: boolean;
  notes?: string[];
}

export interface Demand {
  source: string;
  label: string;
  tempC: number;
  base: number;
  boost: number;
  final: number;
  note?: string;
}

export interface Decision {
  demands?: Demand[];
  target: number;
  sendTime: number;
}

export interface FhEvent {
  id: number;
  t: number;
  level: 'info' | 'warn' | 'critical';
  kind: string;
  msg: string;
  detail?: string;
}

export interface AuditCheck {
  id: string;
  name: string;
  status: 'pass' | 'warn' | 'fail' | 'skip';
  summary: string;
  detail?: string;
}

export interface AuditConflict {
  kind: string;
  name: string;
  pid?: number;
  cmdline?: string;
  evidence: string;
  strong: boolean;
}

export interface AuditReport {
  time: number;
  durationMs: number;
  checks: AuditCheck[];
  conflicts: AuditConflict[];
  takeoverReady: boolean;
  blockers?: string[];
  selWarnings?: string[];
  system: Record<string, string>;
}

export interface GuardView {
  reachable: boolean;
  lastHeartbeatMs: number;
  owned: boolean;
  protectionFires: number;
  lastAction?: string;
  lastActionErr?: string;
  ipmiToolPath?: string;
}

export interface AuditView {
  time: number;
  ready: boolean;
  running: boolean;
  blockers?: string[];
  conflicts: number;
  report?: AuditReport;
}

export interface ProtectionView {
  active: boolean;
  cause: string;
  since: number;
  actionHint: string;
}

export interface LiveState {
  t: number;
  mode: Mode;
  prevMode?: Mode;
  manualPct?: number;
  manualUntil?: number;
  takeoverConfirmed: boolean;
  protection?: ProtectionView;
  health: Health;
  snapshot: Snapshot;
  decision: Decision;
  appliedPct: number;
  appliedAt: number;
  guard?: GuardView;
  audit?: AuditView;
  alarms: FhEvent[];
  demo: boolean;
}

export interface Sample {
  t: number;
  cpu1: number;
  cpu2: number;
  gpu: number;
  gpuPower: number;
  gpuUtil: number;
  inlet: number;
  exhaust: number;
  diskMax: number;
  powerW: number;
  fanTarget: number;
  fanAvgRpm: number;
  fans: number[];
}

export interface CurvePoint {
  temp: number;
  pct: number;
}

export interface Curve {
  points: CurvePoint[];
  protectAt: number;
}

export interface Config {
  version: number;
  tickSeconds: number;
  sensorStaleSec: number;
  gpuExpected: boolean;
  monitorDisks: boolean;
  ipmiToolPath?: string;
  ipmiCmdMinIntervalSec: number;
  ipmiFailThreshold: number;
  ipmiExecTimeoutSec: number;
  minFanPct: number;
  maxFanPct: number;
  deadbandPct: number;
  cpuCurve: Curve;
  gpuCurve: Curve;
  inletCurve: Curve;
  diskCurve: Curve;
  cpuWarnAt: number;
  gpuWarnAt: number;
  gpuRiseFastPerMin: number;
  gpuRiseAdvisoryPerMin: number;
  fanStallRpm: number;
  holdSeconds: number;
  downStepPct: number;
  downMinIntervalSec: number;
  manualDefaultMin: number;
  manualMaxMin: number;
  restoreOnStop: boolean;
  sampleRetentionDays: number;
  eventKeep: number;
  electricityPrice: number;
  electricityTier: number;
  electricityTierYear: number;
}

export const CAUSE_TEXT: Record<string, string> = {
  cpu_over: 'CPU 超过保护温度',
  gpu_over: 'GPU 达到高温保护阈值',
  gpu_rise: 'GPU 温度异常快速上升',
  sensor_stale: '关键传感器数据失效',
  gpu_driver: 'GPU 驱动失去响应',
  ipmi_fail: 'IPMI 命令连续失败（控制状态未知）',
  fan_stall: '风扇停转',
  rpm_mismatch: '实际转速与目标严重不符',
  guard_lost: '特权助手不可达',
  external: '独立看门狗触发保护',
};

export const MODE_TEXT: Record<Mode, string> = {
  monitor: '只读监控',
  auto: '智能模式',
  manual: '手动模式',
  dell: '戴尔原厂',
  protection: '保护状态',
};

// 给小白看的事件分类与级别文案。
export const KIND_TEXT: Record<string, string> = {
  mode_change: '模式',
  fan_set: '风扇',
  protection: '安全保护',
  sensor: '传感器',
  guard: '守护',
  auth: '登录',
  ipmi: '硬件通道',
  sel: '硬件事件',
  audit: '环境检测',
  config: '设置',
  internal: '内部',
};

export const LEVEL_TEXT: Record<string, string> = {
  info: '信息',
  warn: '注意',
  critical: '重要',
};

export const STATE_TEXT: Record<SensorState, string> = {
  ok: '在线',
  absent: '未安装',
  fail: '读取失败',
  unsupported: '不支持',
  stale: '数据过期',
};
