// 询盘管理 API 封装（TASK-08）。
//
// 后端路由见 internal/adminapi/register.go：
//   GET    /api/inquiries            列表
//   GET    /api/inquiries/stats      统计卡
//   GET    /api/inquiries/export     CSV 导出
//   GET    /api/inquiries/:id        详情
//   GET    /api/inquiries/:id/activities  操作记录
//   POST   /api/inquiries/:id/notes  追加跟进备注
//   PATCH  /api/inquiries/:id        改状态 / 备注
//   DELETE /api/inquiries/:id        软删除
import { request } from './client'

/** 询盘状态枚举，与后端 inquiry/status.go 保持一致。 */
export const INQUIRY_STATUSES = ['new', 'contacted', 'quoted', 'won', 'closed', 'spam'] as const
export type InquiryStatus = (typeof INQUIRY_STATUSES)[number]

/** 状态中文名，与后端 inquiry.StatusLabel 保持一致。 */
export const STATUS_LABEL: Record<string, string> = {
  new: '新建',
  contacted: '已联系',
  quoted: '已报价',
  won: '已成交',
  closed: '已关闭',
  spam: '垃圾询盘',
}

/** 状态标签配色（Element Plus tag type）。 */
export const STATUS_TAG: Record<string, string> = {
  new: 'danger',
  contacted: 'warning',
  quoted: 'primary',
  won: 'success',
  closed: 'info',
  spam: 'info',
}

/** 状态流转白名单，与后端 inquiry/status.go 的 allowedTransitions 保持一致。
 *
 * 这里在前端重复一份是为了「渲染按钮时不必再问后端」。如果两边不一致，
 * 结果只是多出一个点了会报错的按钮——后端始终是唯一裁决者，不会因为前端
 * 放行就越权。反之若前端漏了状态，运营会找不到入口，所以改动时两处都要改。
 */
export const NEXT_STATUSES: Record<string, string[]> = {
  new: ['contacted', 'closed', 'spam'],
  contacted: ['quoted', 'closed', 'spam'],
  quoted: ['contacted', 'won', 'closed', 'spam'],
  won: ['closed', 'spam'],
  closed: ['new', 'contacted', 'spam'],
  // 误判为垃圾的询盘要先回到「未成交」阶段，不能直接跳到 quoted / won。
  spam: ['new', 'contacted', 'closed'],
}

/** 返回 from 状态可流转到的状态列表；未知状态返回空数组（不给出任何按钮）。 */
export function nextStatuses(from: string): string[] {
  return NEXT_STATUSES[from] ?? []
}

/** 该状态变更是否需要填写原因（关闭必须说明理由，否则日后无从追溯）。 */
export function statusNeedsReason(to: string): boolean {
  return to === 'closed'
}

export interface InquiryItem {
  id: number
  name: string
  company: string
  email: string
  country: string
  industry: string
  product_type: string
  capacity: string
  pressure: string
  fuel: string
  application: string
  timeline: string
  message: string
  source_page: string
  source_url: string
  status: string
  note: string
  ip: string
  user_agent: string
  lang: string
  created_at: string
  updated_at: string
}

export interface InquiryActivity {
  id: number
  inquiry_id: number
  event_type: string
  from_status: string
  to_status: string
  operator_id: number
  operator: string
  note: string
  created_at: string
}

export interface InquiryStats {
  total: number
  new: number
  week: number
  contacted: number
  quoted: number
  won: number
  closed: number
  spam: number
}

export interface InquiryQuery {
  status?: string
  search?: string
  page?: number
  perPage?: number
}

function toQuery(q: InquiryQuery): string {
  const p = new URLSearchParams()
  if (q.status) p.set('status', q.status)
  if (q.search) p.set('search', q.search)
  if (q.page) p.set('page', String(q.page))
  if (q.perPage) p.set('per_page', String(q.perPage))
  const s = p.toString()
  return s ? `?${s}` : ''
}

export const listInquiries = (q: InquiryQuery = {}) =>
  request<{ items: InquiryItem[]; total: number; page: number; per_page: number }>(`/inquiries${toQuery(q)}`)

export const getInquiryStats = () => request<InquiryStats>('/inquiries/stats')

export const getInquiry = (id: number) => request<InquiryItem>(`/inquiries/${id}`)

export const getInquiryActivities = (id: number) =>
  request<{ items: InquiryActivity[] }>(`/inquiries/${id}/activities`)

export const updateInquiry = (id: number, body: { status?: string; note?: string }) =>
  request<InquiryItem>(`/inquiries/${id}`, { method: 'PATCH', body })

export const addInquiryNote = (id: number, note: string) =>
  request<InquiryItem>(`/inquiries/${id}/notes`, { method: 'POST', body: { note } })

export const deleteInquiry = (id: number) => request<{ id: number }>(`/inquiries/${id}`, { method: 'DELETE' })

/** 导出 CSV 的地址。导出是文件下载，不能走 request<T>（它会尝试解析 JSON），
 *  所以直接拼 URL 交给 window.open。token 通过 query 传递不可行（后端只认
 *  Authorization 头），因此导出走 fetch + blob 下载，见 InquiryView 的 exportCsv。 */
export const exportQueryString = toQuery
