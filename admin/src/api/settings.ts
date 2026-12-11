import { request } from './client'

export interface SettingField {
  value: string
  source: string
  stored: string
  stored_set: boolean
  protected: boolean
}

export interface SettingsResponse {
  settings: Record<string, SettingField>
  sources: Record<string, string>
  theme?: { value: string; source: string }
}

export const fetchSettings = () => request<SettingsResponse>('/settings')

// 字段级更新：只提交本次实际改动的字段（PATCH）。
export const updateSettings = (data: Record<string, string>) =>
  request<SettingsResponse>('/settings', { method: 'PATCH', body: data })
