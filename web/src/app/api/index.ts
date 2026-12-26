// 桶只转发被跨模块真实消费的符号。类型如果只在各自 api 文件与其调用点
// 之间流动，就让调用点直接从源文件 import type —— 全量转发会让
// 「改一个类型要看三个文件」，而且死转发靠 knip（exports=error）拦截。
export { agentApi } from './agent';
export { ALARM_IMPROV_MESSAGE, alarmApi, buildAlarmPayload } from './alarm';
export { authApi, type LoginData, type RegisterData } from './auth';
export { billingApi } from './billing';
export { deviceApi } from './device';
export { musicApi, formatDuration, formatFileSize, type AgentMusic } from './music';
export { modelApi, MODEL_TYPES, type ModelPricing } from './model';
export { skinApi, type SkinConfig } from './skin';
