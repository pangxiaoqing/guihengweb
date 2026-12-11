<script setup lang="ts">
import { ref, onMounted } from 'vue'
import { ElMessage } from 'element-plus'
import { fetchSettings, updateSettings, type SettingField } from '../api/settings'
import { fetchMeta, type MetaData } from '../api/meta'

const meta = ref<MetaData | null>(null)
const settings = ref<Record<string, string>>({})
const fields = ref<Record<string, SettingField>>({})
const baseline = ref<Record<string, string>>({})
const loading = ref(false)
const saving = ref(false)
let saveSeq = 0 // 防乱序：只接受最新一次保存的响应

const EDITABLE = [
  { key: 'site_name', label: '网站名称' },
  { key: 'site_description', label: '网站描述' },
  { key: 'company_name', label: '公司名称' },
  { key: 'contact_email', label: '联系邮箱' },
  { key: 'contact_phone', label: '联系电话' },
  { key: 'whatsapp_number', label: 'WhatsApp 号码' },
  { key: 'whatsapp_message', label: 'WhatsApp 预填消息' },
  { key: 'contact_address', label: '联系地址' },
  { key: 'wechat_qr', label: '微信二维码路径' },
]

function sourceLabel(f?: SettingField): string {
  if (!f) return '—'
  const map: Record<string, string> = { env: '环境变量', db: '数据库', yaml: 'YAML', default: '默认' }
  return map[f.source] ?? f.source
}

async function load() {
  loading.value = true
  try {
    meta.value = await fetchMeta()
    const r = await fetchSettings()
    fields.value = r.settings ?? {}
    const vals: Record<string, string> = {}
    for (const it of EDITABLE) {
      vals[it.key] = fields.value[it.key]?.value ?? ''
    }
    settings.value = { ...vals }
    baseline.value = { ...vals }
  } finally {
    loading.value = false
  }
}

async function save() {
  // 只提交本次实际改动的字段（字段级 PATCH，防丢失更新）。
  const changed: Record<string, string> = {}
  for (const it of EDITABLE) {
    if (settings.value[it.key] !== baseline.value[it.key]) {
      changed[it.key] = settings.value[it.key] ?? ''
    }
  }
  if (Object.keys(changed).length === 0) {
    ElMessage.info('没有需要保存的改动')
    return
  }
  const mySeq = ++saveSeq
  saving.value = true
  try {
    const r = await updateSettings(changed)
    if (mySeq !== saveSeq) return // 迟到响应：忽略，避免覆盖较晚状态
    // 用服务端返回的最新完整配置回显（不用本地旧值）
    fields.value = r.settings ?? {}
    const vals: Record<string, string> = {}
    for (const it of EDITABLE) {
      vals[it.key] = fields.value[it.key]?.value ?? ''
    }
    settings.value = { ...vals }
    baseline.value = { ...vals }
    // 有字段被环境变量覆盖时给出明确提示
    const protectedKeys = EDITABLE.filter((it) => fields.value[it.key]?.protected).map((it) => it.label)
    if (protectedKeys.length) {
      ElMessage.warning('已保存；但以下字段当前由环境变量控制，数据库修改不影响运行值：' + protectedKeys.join('、'))
    } else {
      ElMessage.success('已保存')
    }
  } catch (e: any) {
    if (mySeq !== saveSeq) return
    ElMessage.error(e?.message ?? '保存失败')
    // 失败保留页面编辑状态（不清空 settings）
  } finally {
    if (mySeq === saveSeq) saving.value = false
  }
}

onMounted(load)
</script>

<template>
  <div v-if="meta">
    <h2>站点设置</h2>
    <el-form label-width="120px" style="max-width: 640px">
      <el-form-item v-for="it in EDITABLE" :key="it.key" :label="it.label">
        <el-input
          v-model="settings[it.key]"
          :type="it.key === 'site_description' || it.key === 'whatsapp_message' || it.key === 'contact_address' ? 'textarea' : 'text'"
          :rows="it.key === 'site_description' || it.key === 'contact_address' ? 3 : 2"
        />
        <div class="field-meta">
          <span>来源：{{ sourceLabel(fields[it.key]) }}</span>
          <span v-if="fields[it.key]?.protected" class="protected-tip">由环境变量控制，数据库修改不影响运行值</span>
          <span v-else-if="fields[it.key]?.stored_set && fields[it.key]?.value !== fields[it.key]?.stored">
            数据库值：{{ fields[it.key].stored }}（未生效）
          </span>
        </div>
      </el-form-item>
      <el-form-item label="主题">
        <el-input :model-value="meta.theme" readonly />
        <div class="field-meta"><span>主题由配置文件控制，修改需重启服务</span></div>
      </el-form-item>
      <el-form-item label="语言">
        <el-tag v-for="l in meta.languages" :key="l" style="margin-right: 4px">{{ l }}</el-tag>
      </el-form-item>
      <el-form-item>
        <el-button type="primary" :loading="saving" @click="save">保存</el-button>
      </el-form-item>
    </el-form>
  </div>
</template>

<style scoped>
.field-meta { font-size: 12px; color: #909399; margin-top: 2px; }
.protected-tip { color: #e6a23c; margin-left: 8px; }
</style>
