// 询盘页面的纯逻辑（TASK-08）。
//
// 抽出来的理由和 categories-logic.ts 一样：视图组件里只留「取数 + 渲染」，
// 判断逻辑放在这里可以用 vitest 直接测，不用挂载整个 Element Plus。
import { nextStatuses, statusNeedsReason, STATUS_LABEL } from '../api/inquiry'
import type { InquiryActivity, InquiryItem } from '../api/inquiry'

/** 把后端返回的 RFC3339 时间转成本地时区的 `YYYY-MM-DD HH:mm`。
 *
 * 后端统一存 UTC（tsLayout），直接 slice 会让中国运营看到早 8 小时的时间，
 * 容易误判「今天刚提交的询盘」为昨天，所以必须走 Date 转换。
 * 空串或非法值原样返回，避免表格里出现 `Invalid Date`。
 */
export function formatTime(v: string): string {
  if (!v) return ''
  const d = new Date(v)
  if (Number.isNaN(d.getTime())) return v
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

/** 列表行摘要：优先公司名，没有则用联系人姓名，都为空时给出占位。 */
export function inquiryTitle(it: Pick<InquiryItem, 'company' | 'name'>): string {
  return it.company || it.name || '(未填写)'
}

/** 状态中文名，未知状态原样返回（不吞掉异常数据，便于发现脏值）。 */
export function statusLabel(s: string): string {
  return STATUS_LABEL[s] ?? s
}

/** 详情页可用的状态操作按钮。
 *
 * 与后端 NextStatuses 的区别：后端把「可流转」与「当前状态」都算进去（幂等），
 * 前端不该渲染「改成当前状态」这种没意义的按钮，所以这里过滤掉自身。
 */
export function statusActions(current: string): { status: string; label: string; needReason: boolean }[] {
  return nextStatuses(current)
    .filter((s) => s !== current)
    .map((s) => ({ status: s, label: statusLabel(s), needReason: statusNeedsReason(s) }))
}

/** 校验一次状态变更的输入。返回 null 表示可以提交，否则返回提示文案。
 *
 * 注意「关闭」必须填原因：这是后端的硬约束，前端提前拦一下能少一次往返，
 * 但真正的把关仍在 internal/inquiry/service.go。
 */
export function validateStatusChange(to: string, reason: string): string | null {
  if (statusNeedsReason(to) && !reason.trim()) {
    return '关闭询盘需要填写原因'
  }
  return null
}

/** 校验一条跟进备注。空白备注没有意义，长度上限与后端保持一致（2000 字）。 */
export function validateNote(note: string): string | null {
  const t = note.trim()
  if (!t) return '请填写备注内容'
  if (t.length > 2000) return '备注不能超过 2000 字'
  return null
}

/** 把一条操作记录渲染成一句人话，供详情页时间线显示。 */
export function describeActivity(a: InquiryActivity): string {
  const who = a.operator || '系统'
  switch (a.event_type) {
    case 'status_changed':
      return `${who} 将状态从「${statusLabel(a.from_status)}」改为「${statusLabel(a.to_status)}」`
    case 'note_added':
      return `${who} 添加了跟进备注`
    case 'deleted':
      return `${who} 删除了该询盘`
    default:
      return `${who} 执行了 ${a.event_type}`
  }
}

/** 操作记录的时间线节点配色，与状态标签的语义保持一致。 */
export function activityColor(a: InquiryActivity): string {
  switch (a.event_type) {
    case 'status_changed':
      return a.to_status === 'won' ? '#67c23a' : a.to_status === 'spam' ? '#909399' : '#409eff'
    case 'deleted':
      return '#f56c6c'
    default:
      return '#909399'
  }
}

/** 详情页要展示的字段清单。
 *
 * 用数据驱动而不是在模板里手写十几个 el-descriptions-item，好处是
 * 「哪些字段为空就不显示」这件事只在一个地方判断，不会漏。
 */
export interface DetailField {
  label: string
  value: string
  span?: number
}

export function inquiryDetailFields(it: InquiryItem): DetailField[] {
  const all: DetailField[] = [
    { label: '联系人', value: it.name },
    { label: '公司', value: it.company },
    { label: '邮箱', value: it.email },
    { label: '国家/地区', value: it.country },
    { label: '行业', value: it.industry },
    { label: '产品类型', value: it.product_type },
    { label: '容量/蒸发量', value: it.capacity },
    { label: '压力', value: it.pressure },
    { label: '燃料', value: it.fuel },
    { label: '应用场景', value: it.application },
    { label: '期望交期', value: it.timeline },
    { label: '提交语言', value: it.lang },
    { label: '来源页面', value: it.source_page },
    { label: '来源 URL', value: it.source_url, span: 2 },
    { label: 'IP', value: it.ip },
  ]
  // 空字段不渲染：14 个字段里客户通常只填 6-8 个，全列出来满屏「-」反而看不清重点。
  return all.filter((f) => f.value && f.value.trim() !== '')
}

/** 构造导出 CSV 的请求参数（与列表当前筛选保持一致）。 */
export function buildExportQuery(filter: { status: string; search: string }): string {
  const p = new URLSearchParams()
  if (filter.status) p.set('status', filter.status)
  if (filter.search) p.set('search', filter.search)
  const s = p.toString()
  return s ? `?${s}` : ''
}

/** 从 Content-Disposition 里取文件名，取不到时用兜底名。
 *
 * 后端固定给 inquiries.csv，这里仍做解析是为了将来后端按筛选条件改名时不用改前端。
 */
export function filenameFromDisposition(header: string | null, fallback = 'inquiries.csv'): string {
  if (!header) return fallback
  const m = /filename\*?=(?:UTF-8'')?"?([^";]+)"?/i.exec(header)
  return m ? decodeURIComponent(m[1]) : fallback
}
