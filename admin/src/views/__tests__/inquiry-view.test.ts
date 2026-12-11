// 询盘页面纯逻辑测试（TASK-08 第四阶段）。
//
// 重点覆盖三类容易出错的地方：
//   1. 状态流转按钮与后端白名单是否一致（不一致会导致运营点不动或点出错）；
//   2. 时间格式化是否走了本地时区（后端存 UTC，直接 slice 会差 8 小时）；
//   3. 校验函数能否挡住「关闭不填原因」和空备注。
import { describe, it, expect } from 'vitest'
import {
  formatTime,
  inquiryTitle,
  statusLabel,
  statusActions,
  validateStatusChange,
  validateNote,
  describeActivity,
  inquiryDetailFields,
  buildExportQuery,
  filenameFromDisposition,
} from '../inquiry-logic'
import { nextStatuses, statusNeedsReason, INQUIRY_STATUSES, STATUS_LABEL, type InquiryItem } from '../../api/inquiry'

describe('询盘状态枚举', () => {
  it('六个状态齐全，且每个都有中文名', () => {
    expect(INQUIRY_STATUSES).toEqual(['new', 'contacted', 'quoted', 'won', 'closed', 'spam'])
    for (const s of INQUIRY_STATUSES) {
      expect(STATUS_LABEL[s], `缺少 ${s} 的中文名`).toBeTruthy()
    }
  })

  it('未知状态原样返回，不吞掉脏数据', () => {
    expect(statusLabel('weird')).toBe('weird')
  })
})

describe('状态流转按钮', () => {
  it('new 只能到 contacted / closed / spam', () => {
    expect(nextStatuses('new')).toEqual(['contacted', 'closed', 'spam'])
  })

  it('won 只能到 closed / spam（成交后取消订单需要能纠正）', () => {
    expect(nextStatuses('won')).toEqual(['closed', 'spam'])
  })

  it('spam 只能回到未成交阶段，不能直接跳 quoted / won', () => {
    const n = nextStatuses('spam')
    expect(n).toEqual(['new', 'contacted', 'closed'])
    expect(n).not.toContain('quoted')
    expect(n).not.toContain('won')
  })

  it('未知状态不给出任何按钮（避免渲染点不动的入口）', () => {
    expect(nextStatuses('unknown')).toEqual([])
  })

  it('statusActions 过滤掉当前状态本身', () => {
    const acts = statusActions('quoted')
    expect(acts.map((a) => a.status)).toEqual(['contacted', 'won', 'closed', 'spam'])
    expect(acts.map((a) => a.status)).not.toContain('quoted')
  })

  it('statusActions 带出中文 label 与 needReason', () => {
    const closed = statusActions('new').find((a) => a.status === 'closed')
    expect(closed).toEqual({ status: 'closed', label: '已关闭', needReason: true })
    const contacted = statusActions('new').find((a) => a.status === 'contacted')
    expect(contacted?.needReason).toBe(false)
  })

  it('只有 closed 需要填原因', () => {
    expect(statusNeedsReason('closed')).toBe(true)
    for (const s of ['new', 'contacted', 'quoted', 'won', 'spam']) {
      expect(statusNeedsReason(s), `${s} 不该强制填原因`).toBe(false)
    }
  })
})

describe('状态变更校验', () => {
  it('关闭必须填原因', () => {
    expect(validateStatusChange('closed', '')).toBe('关闭询盘需要填写原因')
    expect(validateStatusChange('closed', '   ')).toBe('关闭询盘需要填写原因')
  })
  it('关闭填了原因即通过', () => {
    expect(validateStatusChange('closed', '客户已选择其他供应商')).toBeNull()
  })
  it('非关闭状态不强制填原因', () => {
    expect(validateStatusChange('contacted', '')).toBeNull()
    expect(validateStatusChange('won', '')).toBeNull()
  })
})

describe('备注校验', () => {
  it('空白备注被拒绝', () => {
    expect(validateNote('')).toBe('请填写备注内容')
    expect(validateNote('  \n ')).toBe('请填写备注内容')
  })
  it('超过 2000 字被拒绝', () => {
    expect(validateNote('a'.repeat(2001))).toBe('备注不能超过 2000 字')
  })
  it('正常备注通过（含边界 2000 字）', () => {
    expect(validateNote('已发报价单')).toBeNull()
    expect(validateNote('a'.repeat(2000))).toBeNull()
  })
})

describe('时间格式化', () => {
  it('UTC 时间转本地时区（不直接 slice 字符串）', () => {
    const s = '2026-12-04T06:30:00Z'
    const d = new Date(s)
    const p = (n: number) => String(n).padStart(2, '0')
    const expected = `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
    expect(formatTime(s)).toBe(expected)
  })
  it('空串返回空串', () => {
    expect(formatTime('')).toBe('')
  })
  it('非法时间原样返回，不产生 Invalid Date', () => {
    expect(formatTime('not-a-time')).toBe('not-a-time')
  })
})

describe('列表标题', () => {
  it('优先公司名', () => {
    expect(inquiryTitle({ company: 'ACME', name: 'Tom' })).toBe('ACME')
  })
  it('没有公司名时用联系人', () => {
    expect(inquiryTitle({ company: '', name: 'Tom' })).toBe('Tom')
  })
  it('都为空时给占位', () => {
    expect(inquiryTitle({ company: '', name: '' })).toBe('(未填写)')
  })
})

describe('操作记录文案', () => {
  const base = { id: 1, inquiry_id: 1, operator_id: 1, operator: 'admin', note: '', created_at: '' }
  it('状态变更写成一句人话', () => {
    expect(
      describeActivity({ ...base, event_type: 'status_changed', from_status: 'new', to_status: 'contacted' }),
    ).toBe('admin 将状态从「新建」改为「已联系」')
  })
  it('备注与删除各有自己的文案', () => {
    expect(describeActivity({ ...base, event_type: 'note_added', from_status: '', to_status: '' })).toBe(
      'admin 添加了跟进备注',
    )
    expect(describeActivity({ ...base, event_type: 'deleted', from_status: '', to_status: '' })).toBe(
      'admin 删除了该询盘',
    )
  })
  it('操作人为空时显示「系统」而不是空白', () => {
    expect(
      describeActivity({ ...base, operator: '', event_type: 'note_added', from_status: '', to_status: '' }),
    ).toBe('系统 添加了跟进备注')
  })
})

describe('详情字段', () => {
  const full: InquiryItem = {
    id: 1,
    name: 'Tom',
    company: 'ACME',
    email: 'tom@acme.com',
    country: 'US',
    industry: '',
    product_type: '电加热',
    capacity: '1t/h',
    pressure: '1.0MPa',
    fuel: '电',
    application: '',
    timeline: '',
    message: 'hello',
    source_page: 'product-electric',
    source_url: '/en/product/electric',
    status: 'new',
    note: '',
    ip: '1.2.3.4',
    user_agent: 'UA',
    lang: 'en',
    created_at: '',
    updated_at: '',
  }

  it('空字段被过滤，不渲染成一排「-」', () => {
    const fields = inquiryDetailFields(full)
    const labels = fields.map((f) => f.label)
    expect(labels).toContain('联系人')
    expect(labels).toContain('产品类型')
    expect(labels).not.toContain('行业')
    expect(labels).not.toContain('应用场景')
    expect(labels).not.toContain('期望交期')
  })

  it('来源 URL 独占一行（span=2）', () => {
    const url = inquiryDetailFields(full).find((f) => f.label === '来源 URL')
    expect(url?.span).toBe(2)
  })

  it('全空字段时返回空数组', () => {
    const empty = { ...full, name: '', company: '', email: '', country: '', product_type: '', capacity: '', pressure: '', fuel: '', source_page: '', source_url: '', ip: '', lang: '' }
    expect(inquiryDetailFields(empty)).toEqual([])
  })
})

describe('导出参数', () => {
  it('无筛选时为空串', () => {
    expect(buildExportQuery({ status: '', search: '' })).toBe('')
  })
  it('带状态与关键词时正确编码', () => {
    expect(buildExportQuery({ status: 'new', search: 'acme' })).toBe('?status=new&search=acme')
  })
  it('中文关键词被 URL 编码', () => {
    const q = buildExportQuery({ status: '', search: '电加热' })
    expect(q).toContain('search=%E7%94%B5%E5%8A%A0%E7%83%AD')
  })
})

describe('导出文件名', () => {
  it('从 Content-Disposition 解析', () => {
    expect(filenameFromDisposition('attachment; filename="inquiries.csv"')).toBe('inquiries.csv')
  })
  it('无头时用兜底名', () => {
    expect(filenameFromDisposition(null)).toBe('inquiries.csv')
  })
  it('解析不到时也用兜底名', () => {
    expect(filenameFromDisposition('attachment')).toBe('inquiries.csv')
  })
})
