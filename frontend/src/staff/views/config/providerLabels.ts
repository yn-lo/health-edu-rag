import type { AIProviderType } from '@/shared'

export const providerLabels: Record<AIProviderType, string> = {
  llm: '对话模型',
  embedding: '向量模型',
  rerank: '重排模型',
}
