<script setup lang="ts">
// 询盘管理页（TASK-08 第四阶段）。
//
// 布局：顶部统计卡 → 筛选条 → 列表 → 右侧详情抽屉。
// 权限：inquiry.read 可看全部，inquiry.manage 才能改状态 / 加备注 / 删除。
// 读权限不足时后端会 403，页面显示空态而不是白屏。
import { ref, computed, onMounted } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import {
  listInquiries,
  getInquiryStats,
  getInquiry,
  getInquiryActivities,
  updateInquiry,
  addInquiryNote,
  deleteInquiry,
  exportQueryString,
  INQUIRY_STATUSES,
  STATUS_LABEL,
  STATUS_TAG,
  type InquiryItem,
  type InquiryActivity,
  type InquiryStats,
} from '../api/inquiry'
import {
  formatTime,
  inquiryTitle,
  statusLabel,
  statusActions,
  validateStatusChange,
  validateNote,
  describeActivity,
  activityColor,
  inquiryDetailFields,
  filenameFromDisposition,
} from './inquiry-logic'
import { useAuthStore } from '../stores/auth'

const auth = useAuthStore()
const canManage = computed(() => auth.hasPerm('inquiry.manage'))

const items = ref<InquiryItem[]>([])
const total = ref(0)
const page = ref(1)
const perPage = ref(20)
const loading = ref(false)
const stats = ref<InquiryStats | null>(null)

const statusFilter = ref('')
const keyword = ref('')
let searchTimer: number | null = null

// 详情抽屉
const drawer = ref(false)
const current = ref<InquiryItem | null>(null)
const activities = ref<InquiryActivity[]>([])
const detailLoading = ref(false)

// 状态变更弹窗
const statusDialog = ref(false)
const statusTarget = ref<{ status: string; label: string; needReason: boolean } | null>(null)
const statusReason = ref('')
const statusSubmitting = ref(false)

// 备注输入
const noteText = ref('')
const noteSubmitting = ref(false)

async function loadStats() {
  try {
    stats.value = await getInquiryStats()
  } catch {
    // 统计卡失败不影响列表，静默降级（权限不足时列表本身也会报错）
    stats.value = null
  }
}

async function load() {
  loading.value = true
  try {
    const r = await listInquiries({
      status: statusFilter.value,
      search: keyword.value.trim(),
      page: page.value,
      perPage: perPage.value,
    })
    items.value = r.items ?? []
    total.value = r.total ?? 0
  } catch (e: any) {
    items.value = []
    total.value = 0
    ElMessage.error(e.message ?? '加载询盘失败')
  } finally {
    loading.value = false
  }
}

async function refresh() {
  await Promise.all([load(), loadStats()])
}

onMounted(refresh)

function onSearchInput() {
  if (searchTimer) window.clearTimeout(searchTimer)
  // 300ms 防抖：关键词是模糊匹配，每敲一个字都查一次会给 SQLite 造成无谓压力。
  searchTimer = window.setTimeout(() => {
    page.value = 1
    load()
  }, 300)
}

function onFilterChange() {
  page.value = 1
  load()
}

function onPageChange(p: number) {
  page.value = p
  load()
}

function onSizeChange(s: number) {
  perPage.value = s
  page.value = 1
  load()
}

async function openDetail(row: InquiryItem) {
  drawer.value = true
  detailLoading.value = true
  noteText.value = ''
  activities.value = []
  try {
    // 列表返回的字段已经够展示，但仍重新取一次详情 + 操作记录：
    // 列表可能是几分钟前加载的，状态已被同事改过。
    const [d, a] = await Promise.all([getInquiry(row.id), getInquiryActivities(row.id)])
    current.value = d
    activities.value = a.items ?? []
  } catch (e: any) {
    ElMessage.error(e.message ?? '加载详情失败')
    drawer.value = false
  } finally {
    detailLoading.value = false
  }
}

async function reloadDetail() {
  if (!current.value) return
  const id = current.value.id
  const [d, a] = await Promise.all([getInquiry(id), getInquiryActivities(id)])
  current.value = d
  activities.value = a.items ?? []
  // 抽屉里改了状态，列表也要同步（否则关掉抽屉看到的是旧状态）
  const idx = items.value.findIndex((x) => x.id === id)
  if (idx >= 0) items.value[idx] = { ...items.value[idx], status: d.status, note: d.note }
  await loadStats()
}

const actions = computed(() => (current.value ? statusActions(current.value.status) : []))
const detailFields = computed(() => (current.value ? inquiryDetailFields(current.value) : []))

function openStatusDialog(a: { status: string; label: string; needReason: boolean }) {
  statusTarget.value = a
  statusReason.value = ''
  statusDialog.value = true
}

async function submitStatus() {
  if (!current.value || !statusTarget.value) return
  const err = validateStatusChange(statusTarget.value.status, statusReason.value)
  if (err) {
    ElMessage.warning(err)
    return
  }
  statusSubmitting.value = true
  try {
    await updateInquiry(current.value.id, {
      status: statusTarget.value.status,
      note: statusReason.value.trim(),
    })
    ElMessage.success('状态已更新')
    statusDialog.value = false
    await reloadDetail()
  } catch (e: any) {
    ElMessage.error(e.message ?? '更新失败')
  } finally {
    statusSubmitting.value = false
  }
}

async function submitNote() {
  if (!current.value) return
  const err = validateNote(noteText.value)
  if (err) {
    ElMessage.warning(err)
    return
  }
  noteSubmitting.value = true
  try {
    await addInquiryNote(current.value.id, noteText.value.trim())
    ElMessage.success('备注已添加')
    noteText.value = ''
    await reloadDetail()
  } catch (e: any) {
    ElMessage.error(e.message ?? '添加失败')
  } finally {
    noteSubmitting.value = false
  }
}

async function remove(row: InquiryItem) {
  try {
    await ElMessageBox.confirm(
      `确认删除「${inquiryTitle(row)}」的询盘？删除后不会出现在列表中，但数据与操作记录仍保留在数据库里。`,
      '删除询盘',
      { type: 'warning', confirmButtonText: '删除', cancelButtonText: '取消' },
    )
  } catch {
    return
  }
  try {
    await deleteInquiry(row.id)
    ElMessage.success('已删除')
    if (current.value?.id === row.id) drawer.value = false
    // 当前页删空了就回退一页，避免停在一个空列表上
    if (items.value.length === 1 && page.value > 1) page.value -= 1
    await refresh()
  } catch (e: any) {
    ElMessage.error(e.message ?? '删除失败')
  }
}

// 导出走 fetch + blob：后端只认 Authorization 头，直接 window.open 拿不到 token。
const exporting = ref(false)
async function exportCsv() {
  exporting.value = true
  try {
    const token = auth.token
    const qs = exportQueryString({ status: statusFilter.value, search: keyword.value.trim() })
    const res = await fetch(`/api/inquiries/export${qs}`, {
      headers: token ? { Authorization: `Bearer ${token}` } : {},
    })
    if (!res.ok) {
      const data = await res.json().catch(() => ({}))
      throw { message: data.message ?? '导出失败' }
    }
    const blob = await res.blob()
    const name = filenameFromDisposition(res.headers.get('Content-Disposition'))
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = name
    a.click()
    URL.revokeObjectURL(url)
    ElMessage.success('已导出')
  } catch (e: any) {
    ElMessage.error(e.message ?? '导出失败')
  } finally {
    exporting.value = false
  }
}

const statCards = computed(() => {
  const s = stats.value
  if (!s) return []
  return [
    { key: 'total', label: '全部', value: s.total, color: '#303133' },
    { key: 'new', label: '待处理', value: s.new, color: '#f56c6c' },
    { key: 'week', label: '近 7 天', value: s.week, color: '#e6a23c' },
    { key: 'contacted', label: '已联系', value: s.contacted, color: '#e6a23c' },
    { key: 'quoted', label: '已报价', value: s.quoted, color: '#409eff' },
    { key: 'won', label: '已成交', value: s.won, color: '#67c23a' },
    { key: 'closed', label: '已关闭', value: s.closed, color: '#909399' },
  ]
})
</script>

<template>
  <div>
    <h2>询盘管理</h2>

    <!-- 统计卡：点击即按状态筛选，比在下拉里翻更快 -->
    <div v-if="statCards.length" class="stats">
      <div
        v-for="c in statCards"
        :key="c.key"
        class="stat-card"
        :class="{ active: statusFilter === (c.key === 'total' || c.key === 'week' ? '' : c.key) }"
        @click="c.key === 'week' ? null : ((statusFilter = c.key === 'total' ? '' : c.key), onFilterChange())"
      >
        <div class="stat-value" :style="{ color: c.color }">{{ c.value }}</div>
        <div class="stat-label">{{ c.label }}</div>
      </div>
    </div>

    <el-form inline style="margin-top: 12px">
      <el-form-item label="状态">
        <el-select v-model="statusFilter" style="width: 140px" clearable placeholder="全部" @change="onFilterChange">
          <el-option v-for="s in INQUIRY_STATUSES" :key="s" :label="STATUS_LABEL[s]" :value="s" />
        </el-select>
      </el-form-item>
      <el-form-item label="搜索">
        <el-input
          v-model="keyword"
          style="width: 260px"
          placeholder="公司 / 姓名 / 邮箱 / 国家"
          clearable
          @input="onSearchInput"
          @clear="onFilterChange"
        />
      </el-form-item>
      <el-form-item>
        <el-button :loading="loading" @click="refresh">刷新</el-button>
        <el-button :loading="exporting" @click="exportCsv">导出 CSV</el-button>
      </el-form-item>
    </el-form>

    <el-table v-loading="loading" :data="items" row-key="id" style="margin-top: 8px">
      <el-table-column label="客户" min-width="180">
        <template #default="{ row }">
          <div class="cust">
            <span class="cust-name">{{ inquiryTitle(row) }}</span>
            <span v-if="row.company && row.name" class="cust-sub">{{ row.name }}</span>
          </div>
        </template>
      </el-table-column>
      <el-table-column prop="email" label="邮箱" min-width="180" show-overflow-tooltip />
      <el-table-column prop="country" label="国家/地区" width="120" />
      <el-table-column prop="product_type" label="产品类型" width="130" show-overflow-tooltip />
      <el-table-column label="状态" width="100">
        <template #default="{ row }">
          <el-tag :type="(STATUS_TAG[row.status] as any) ?? 'info'" size="small">{{ statusLabel(row.status) }}</el-tag>
        </template>
      </el-table-column>
      <el-table-column label="提交时间" width="150">
        <template #default="{ row }">{{ formatTime(row.created_at) }}</template>
      </el-table-column>
      <el-table-column label="操作" width="150" fixed="right">
        <template #default="{ row }">
          <el-button link type="primary" @click="openDetail(row)">详情</el-button>
          <el-button v-if="canManage" link type="danger" @click="remove(row)">删除</el-button>
        </template>
      </el-table-column>
      <template #empty>
        <el-empty :description="loading ? '加载中' : '暂无询盘'" />
      </template>
    </el-table>

    <el-pagination
      v-if="total > 0"
      style="margin-top: 16px; justify-content: flex-end"
      layout="total, sizes, prev, pager, next"
      :total="total"
      :current-page="page"
      :page-size="perPage"
      :page-sizes="[20, 50, 100]"
      @current-change="onPageChange"
      @size-change="onSizeChange"
    />

    <!-- 详情抽屉 -->
    <el-drawer v-model="drawer" :title="current ? inquiryTitle(current) : '询盘详情'" size="620px">
      <div v-loading="detailLoading">
        <template v-if="current">
          <div class="status-row">
            <el-tag :type="(STATUS_TAG[current.status] as any) ?? 'info'">{{ statusLabel(current.status) }}</el-tag>
            <span class="muted">提交于 {{ formatTime(current.created_at) }}</span>
          </div>

          <!-- 状态操作 -->
          <div v-if="canManage" class="block">
            <div class="block-title">状态处理</div>
            <div class="status-actions">
              <el-button
                v-for="a in actions"
                :key="a.status"
                size="small"
                :type="a.status === 'spam' ? 'info' : a.status === 'won' ? 'success' : 'default'"
                @click="openStatusDialog(a)"
              >
                {{ a.label }}
              </el-button>
              <span v-if="!actions.length" class="muted">当前状态没有可执行的流转</span>
            </div>
          </div>

          <!-- 需求详情 -->
          <div class="block">
            <div class="block-title">需求信息</div>
            <el-descriptions :column="2" border size="small">
              <el-descriptions-item
                v-for="f in detailFields"
                :key="f.label"
                :label="f.label"
                :span="f.span ?? 1"
              >
                {{ f.value }}
              </el-descriptions-item>
            </el-descriptions>
            <div v-if="current.message" class="msg">
              <div class="msg-label">客户留言</div>
              <div class="msg-body">{{ current.message }}</div>
            </div>
          </div>

          <!-- 内部备注 -->
          <div class="block">
            <div class="block-title">内部备注</div>
            <el-input
              v-model="noteText"
              type="textarea"
              :rows="3"
              maxlength="2000"
              show-word-limit
              :disabled="!canManage"
              placeholder="记录本次沟通情况，例如：已发报价单，等客户确认"
            />
            <el-button
              v-if="canManage"
              type="primary"
              size="small"
              style="margin-top: 8px"
              :loading="noteSubmitting"
              @click="submitNote"
            >
              添加备注
            </el-button>
          </div>

          <!-- 操作记录 -->
          <div class="block">
            <div class="block-title">操作记录</div>
            <el-timeline v-if="activities.length">
              <el-timeline-item
                v-for="a in activities"
                :key="a.id"
                :timestamp="formatTime(a.created_at)"
                :color="activityColor(a)"
              >
                <div>{{ describeActivity(a) }}</div>
                <div v-if="a.note" class="act-note">{{ a.note }}</div>
              </el-timeline-item>
            </el-timeline>
            <div v-else class="muted">暂无操作记录</div>
          </div>

          <div v-if="current.user_agent" class="ua">
            <span class="muted">User-Agent：</span>{{ current.user_agent }}
          </div>
        </template>
      </div>
    </el-drawer>

    <!-- 状态变更弹窗 -->
    <el-dialog v-model="statusDialog" :title="`标记为「${statusTarget?.label ?? ''}」`" width="440px">
      <el-form label-position="top">
        <el-form-item :label="statusTarget?.needReason ? '原因（必填）' : '说明（可选）'">
          <el-input
            v-model="statusReason"
            type="textarea"
            :rows="3"
            :placeholder="statusTarget?.needReason ? '关闭需要说明原因，便于日后追溯' : '可补充本次变更的说明'"
          />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="statusDialog = false">取消</el-button>
        <el-button type="primary" :loading="statusSubmitting" @click="submitStatus">确认</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.stats {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(110px, 1fr));
  gap: 12px;
  margin-top: 12px;
}
.stat-card {
  border: 1px solid #ebeef5;
  border-radius: 6px;
  padding: 12px;
  cursor: pointer;
  transition: border-color 0.15s, box-shadow 0.15s;
}
.stat-card:hover { border-color: #c6e2ff; box-shadow: 0 2px 8px rgba(64, 158, 255, 0.12); }
.stat-card.active { border-color: #409eff; }
.stat-value { font-size: 22px; font-weight: 600; line-height: 1.2; }
.stat-label { font-size: 12px; color: #909399; margin-top: 4px; }

.cust { display: flex; flex-direction: column; }
.cust-name { font-weight: 500; }
.cust-sub { font-size: 12px; color: #909399; }

.status-row { display: flex; align-items: center; gap: 10px; margin-bottom: 16px; }
.muted { color: #909399; font-size: 13px; }

.block { margin-bottom: 22px; }
.block-title { font-weight: 600; margin-bottom: 10px; font-size: 14px; }
.status-actions { display: flex; flex-wrap: wrap; gap: 8px; }

.msg { margin-top: 12px; }
.msg-label { font-size: 12px; color: #909399; margin-bottom: 4px; }
.msg-body {
  white-space: pre-wrap;
  background: #f5f7fa;
  border-radius: 4px;
  padding: 10px;
  font-size: 13px;
  line-height: 1.7;
}

.act-note {
  margin-top: 4px;
  font-size: 13px;
  color: #606266;
  white-space: pre-wrap;
}

.ua { font-size: 12px; color: #909399; word-break: break-all; margin-top: 8px; }
</style>
