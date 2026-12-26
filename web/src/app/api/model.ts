import { http } from '@/app/platform/http';

/**
 * 模型计费。
 *
 * 用户在积分页只看到「扣了多少」，看不到「为什么是这个价」。
 * 这一层把定价摊开给他看。
 */

/**
 * 定价条目。字段名以实测为准 —— 服务端已经把美元价换算成积分价了
 * （*CreditPrice），前端不要自己乘 creditsPerDollar，否则换算规则一改就对不上。
 */
export interface ModelPricing {
  id: string | number;
  configId?: string | null;
  modelName: string;
  modelType?: string | null;
  providerName?: string | null;
  isDefault?: boolean | null;
  description?: string | null;

  /** 每百万 token 的美元价 */
  inputTokenPrice?: number | null;
  outputTokenPrice?: number | null;
  cachedInputTokenPrice?: number | null;
  reasoningTokenPrice?: number | null;
  /** 按字符计费的能力（TTS）用这个 */
  pricePerMillionChars?: number | null;

  /** 服务端换算好的积分价，展示优先用它 */
  inputTokenCreditPrice?: number | null;
  outputTokenCreditPrice?: number | null;
  creditPerMillionChars?: number | null;

  creditsPerDollar?: number | null;
  /** per_request 表示按次计费，此时看 creditCost */
  unit?: string | null;
  creditCost?: number | null;
  isEnabled?: boolean | null;
}

export interface ModelConfig {
  id: string | number;
  modelName?: string | null;
  modelCode?: string | null;
  modelType?: string | null;
  isDefault?: number | boolean | null;
  isEnabled?: number | boolean | null;
}

/** 服务端支持的能力类型，用于分组展示 */
export const MODEL_TYPES = ['LLM', 'TTS', 'ASR', 'VLLM', 'Intent', 'Memory'] as const;

export const modelApi = {
  pricing: (modelType: string) =>
    http.get<ModelPricing[]>('/api/model-pricing/list', {
      params: { modelType },
      silent: true,
    }),

  list: (modelType: string) =>
    http.get<{ list?: ModelConfig[]; records?: ModelConfig[] }>('/models/list', {
      params: { modelType, page: 1, limit: 100 },
      silent: true,
    }),
};
