<script setup lang="ts">
import { shallowReactive, computed, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import GuidancePanel from '../GuidancePanel.vue'
import { conversationIssueLabel, dataPolicyLabel } from '../conversation-view'
import UButton from '@nuxt/ui/components/Button.vue'
import { errorText, formatTime, jobLabel, scopeLabel, sourceLabel, useWorkspace, verdictLabel } from '../workspace'
import { isDefiniteRejection, LatestRead, Mutation } from '../workspace-state'
import { ApiError } from '../api'
import type { AuditRecord, ExecutionPlan, Job, ReportRecord, Snapshot } from '../workspace-types'

const workspace = useWorkspace(), route = useRoute(), router = useRouter()
const selected = ref<ReportRecord | null>(null), content = ref('')
const error = ref(''), loading = ref(false), busy = ref(false)
const reports = ref<ReportRecord[]>([]), moreReports = ref(false), listingMore = ref(false)
const format = ref<'json' | 'markdown'>('markdown'), auditID = ref('')
const baseline = ref<AuditRecord | null>(null), recheckError = ref('')
const recheckSnapshot = ref(''), recheckPlan = ref<ExecutionPlan | null>(null)
const latestSources = ref<Snapshot[]>([])
const routeAudit = computed(() => typeof route.query.audit_id === 'string' ? route.query.audit_id : '')
const routeReport = computed(() => typeof route.params.id === 'string' ? route.params.id : '')
const reportMutation = shallowReactive(new Mutation<{ audit_id: string; format: 'json' | 'markdown' }, ReportRecord>())
const recheckMutation = shallowReactive(new Mutation<{ plan_id: string }, Job>())
const reads = new LatestRead()
let contextGeneration = 0
const cachedReport = workspace.drafts.get('report-create') as { body: { audit_id: string; format: 'json' | 'markdown' }; key: string } | undefined
const cachedRecheck = workspace.drafts.get('recheck-start') as { body: { plan_id: string }; key: string; reportID: string } | undefined
const pendingRecheckReport = ref(cachedRecheck?.reportID ?? '')
if (cachedReport) { reportMutation.restorePending(cachedReport.body, cachedReport.key); auditID.value = cachedReport.body.audit_id; format.value = cachedReport.body.format }
if (cachedRecheck) recheckMutation.restorePending(cachedRecheck.body, cachedRecheck.key)
const completed = computed(() => workspace.jobs.value.filter(job => !!job.result_ref))
const baselineJob = computed(() => selected.value?.job_id || completed.value.find(job => job.result_ref === selected.value?.audit_id)?.id || '')
const sourceOptions = computed(() => {
  const old = baseline.value
  if (!old) return []
  const sources = new Map([...workspace.snapshots.value, ...latestSources.value].map(item => [item.id, item]))
  return [...sources.values()].filter(item => item.id !== old.snapshot_id && item.policy_scope_ref === old.result.input_manifest.policy_scope.ref)
    .sort((a, b) => b.created_at.localeCompare(a.created_at))
})
const recheckSource = computed(() => sourceOptions.value.find(item => item.id === recheckSnapshot.value))
const markdown = computed(() => {
  const lines = content.value.split('\n')
  const evidenceStart = lines.indexOf('## 证据索引')
  return {
    body: (evidenceStart < 0 ? lines : lines.slice(0, evidenceStart)).map(text => ({
      text: text.replace(/^#{1,3}\s+|^-\s+/, ''),
      kind: text.startsWith('# ') ? 'h2' : text.startsWith('## ') ? 'h3' : text.startsWith('- ') ? 'li' : 'p',
    })),
    evidence: evidenceStart < 0 ? '' : lines.slice(evidenceStart + 1).join('\n').trim(),
  }
})
const publicJSON = computed(() => { if (selected.value?.format !== 'json') return null; try { return JSON.parse(content.value) as { qualification?: string; collected_at?: string; evaluation_at?: string; findings?: { alias: string; rule_id: string; verdict: string; explanation: string; severity: string; remediation_priority: string }[]; coverage?: { complete: boolean } } } catch { return null } })
async function load() {
  contextGeneration++
  const current = reads.begin(), audit = routeAudit.value, id = routeReport.value
  error.value = ''; recheckError.value = ''; selected.value = null; baseline.value = null; content.value = ''
  recheckSnapshot.value = ''; recheckPlan.value = null; busy.value = false; listingMore.value = false
  if (!reportMutation.pendingBody) auditID.value = audit
  if (audit && reports.value.some(report => report.audit_id !== audit)) reports.value = []
  loading.value = true
  try {
    const page = await workspace.api.reports(0, audit)
    if (!current()) return
    reports.value = page.items; moreReports.value = page.items.length === 100
    const report = id ? await workspace.api.report(id) : audit ? page.items[0] : undefined
    if (!current() || !report) return
    if (audit && report.audit_id !== audit) throw new Error('这份报告不属于当前审计，请从本次结果重新打开报告。')
    const body = await workspace.api.reportContent(report.id)
    const text = await body.text()
    if (!current()) return
    selected.value = report; content.value = text
    if (!reportMutation.pendingBody) auditID.value = report.audit_id
    if (!baselineJob.value) return
    const [old, sources] = await Promise.allSettled([workspace.api.jobResult(baselineJob.value), workspace.api.snapshots()])
    if (!current()) return
    if (sources.status === 'fulfilled') latestSources.value = sources.value.items
    if (old.status === 'fulfilled' && old.value.audit?.id === report.audit_id) baseline.value = old.value.audit
    else recheckError.value = '暂时读不到原审计资料。请重新读取报告后再预览复审。'
  } catch (cause) { if (current()) error.value = errorText(cause) }
  finally { if (current()) loading.value = false }
}
async function loadMore() {
  if (listingMore.value || loading.value) return
  const context = contextGeneration
  listingMore.value = true
  try {
    const page = await workspace.api.reports(reports.value.length, routeAudit.value)
    if (context !== contextGeneration) return
    const saved = new Set(reports.value.map(item => item.id))
    reports.value.push(...page.items.filter(item => !saved.has(item.id)))
    moreReports.value = page.items.length === 100
  } catch (cause) { if (context === contextGeneration) error.value = errorText(cause) }
  finally { if (context === contextGeneration) listingMore.value = false }
}
function reportLocation(id: string) {
  return { path: `/reports/${id}`, query: routeAudit.value ? { audit_id: routeAudit.value } : {} }
}
function sourceOption(item: Snapshot) {
  const scope = item.input.scope
  return `${sourceLabel(item.source_kind)} · ${scopeLabel(scope.boundary, scope.direction)} · ${formatTime(item.input.collected_at)} · 保存于 ${formatTime(item.created_at)}`
}
async function generate() {
  if (!auditID.value || busy.value || loading.value) return
  const context = contextGeneration, current = () => context === contextGeneration
  busy.value = true; error.value = ''
  try { const report = await reportMutation.submit(reportMutation.pendingBody ?? { audit_id: auditID.value, format: format.value }, (request, key) => workspace.api.createReport(request.audit_id, request.format, key)); workspace.drafts.delete('report-create'); if (!current()) return; await workspace.refresh(); if (current()) await router.push(reportLocation(report.id)) }
  catch (cause) { if (isDefiniteRejection(cause)) { reportMutation.discard(); workspace.drafts.delete('report-create') }; if (current()) error.value = errorText(cause) }
  finally { if (current()) busy.value = false }
}
async function download() {
  if (!selected.value) return
  const report = selected.value, context = contextGeneration, current = () => context === contextGeneration
  busy.value = true; error.value = ''
  try { const blob = await workspace.api.reportContent(report.id); const url = URL.createObjectURL(blob); const link = document.createElement('a'); link.href = url; link.download = `audit-report-${report.id}.${report.format === 'json' ? 'json' : 'md'}`; link.click(); URL.revokeObjectURL(url) }
  catch (cause) { if (current()) error.value = errorText(cause) }
  finally { if (current()) busy.value = false }
}
async function previewRecheck() {
  if (!baselineJob.value || !recheckSource.value || busy.value || loading.value || recheckMutation.pendingBody) return
  const baseline = baselineJob.value, snapshotID = recheckSnapshot.value, reportID = selected.value?.id
  const context = contextGeneration, current = () => context === contextGeneration
  busy.value = true; recheckError.value = ''; recheckPlan.value = null
  try {
    const plan = await workspace.api.recheck(baseline, snapshotID)
    if (current() && selected.value?.id === reportID && recheckSnapshot.value === snapshotID) recheckPlan.value = plan
  } catch (cause) {
    if (current()) recheckError.value = cause instanceof ApiError && cause.code === 'RECHECK_NOT_COMPARABLE'
      ? '这份资料缺少原审计中的对象。请重新采集这些对象，或选择另一份包含它们的资料。'
      : errorText(cause)
  } finally { if (current()) busy.value = false }
}
async function startRecheck() {
  if (busy.value || !recheckMutation.pendingBody && !recheckPlan.value) return
  const context = contextGeneration, current = () => context === contextGeneration
  pendingRecheckReport.value ||= selected.value?.id ?? ''
  busy.value = true; recheckError.value = ''
  try { const job = await recheckMutation.submit(recheckMutation.pendingBody ?? { plan_id: recheckPlan.value!.id }, (request, key) => workspace.api.startJob(request.plan_id, key)); workspace.drafts.delete('recheck-start'); pendingRecheckReport.value = ''; workspace.updateJob(job); if (current()) await router.push(`/audits/${job.id}`) }
  catch (cause) { if (isDefiniteRejection(cause)) { recheckMutation.discard(); if (current()) recheckPlan.value = null; workspace.drafts.delete('recheck-start'); pendingRecheckReport.value = '' }; if (current()) recheckError.value = errorText(cause) }
  finally { if (current()) busy.value = false }
}
onBeforeUnmount(() => {
  contextGeneration++
  reads.invalidate()
  if (reportMutation.pendingBody && reportMutation.key) workspace.drafts.set('report-create', { body: reportMutation.pendingBody, key: reportMutation.key })
  if (recheckMutation.pendingBody && recheckMutation.key) workspace.drafts.set('recheck-start', { body: recheckMutation.pendingBody, key: recheckMutation.key, reportID: pendingRecheckReport.value })
})
watch([routeReport, routeAudit], () => { void load() }, { immediate: true })
watch(recheckSnapshot, () => { recheckPlan.value = null; recheckError.value = '' })
</script>

<template>
  <div class="workspace-page">
    <header class="page-title">
      <div><h1>报告与复审</h1><p>查看审计结果和报告生成时保存的审阅记录。</p></div>
      <div class="small-actions">
        <RouterLink v-if="routeAudit || routeReport" to="/reports">查看全部报告</RouterLink>
        <UButton color="neutral" variant="outline" :disabled="loading || busy" @click="load">重新读取</UButton>
      </div>
    </header>
    <p v-if="error" class="notice notice-error" role="alert">{{ error }}</p>
    <section v-if="recheckMutation.pendingBody && recheckMutation.state === 'unsaved'" class="notice notice-warning">
      <p>上一笔复审的启动结果尚未确认。</p>
      <RouterLink v-if="pendingRecheckReport && selected?.id !== pendingRecheckReport" :to="`/reports/${pendingRecheckReport}`">返回原报告核对复审</RouterLink>
      <UButton v-else :disabled="busy || loading" @click="startRecheck">以原计划标识核对复审</UButton>
    </section>
    <div class="reports-layout">
      <div class="report-detail">
        <template v-if="selected">
          <div class="report-meta"><span class="tag tag-neutral">固定版本</span><span v-if="baseline">{{ scopeLabel(baseline.result.input_manifest.policy_scope.boundary, baseline.result.input_manifest.policy_scope.direction) }} · {{ sourceLabel(baseline.result.input_manifest.source_kind) }}</span><span>{{ formatTime(selected.created_at) }}</span><span>{{ selected.format === 'json' ? 'JSON' : 'Markdown' }}</span></div>
          <nav class="report-actions" aria-label="报告操作">
            <UButton color="neutral" variant="outline" :disabled="busy" @click="download">下载固定{{ selected.format === 'json' ? ' JSON' : ' Markdown' }}</UButton>
            <RouterLink v-if="baselineJob" :to="`/audits/${baselineJob}`">查看原任务</RouterLink>
            <RouterLink :to="{ path: '/findings', query: { audit_id: selected.audit_id } }">审阅原发现</RouterLink>
            <a href="#report-versions">查看版本与导出</a>
          </nav>
          <section id="report-recheck" class="workspace-section recheck-section">
            <h2>用新资料复审</h2>
            <p class="section-description">重新采集原对象，或导入同一范围的更新资料，再在此选择。复审会另存一次审计和比较结果。</p>
            <RouterLink :to="baseline?.result.input_manifest.source_kind === 'live_readonly' ? '/overview#cloud-collection-title' : '/overview#snapshot-file'">去采集或导入资料</RouterLink>
            <p v-if="recheckSource && baseline && recheckSource.source_kind !== baseline.result.input_manifest.source_kind" class="notice notice-warning">这份资料与原报告来源不同，复审会标记为不可比较。要对比前后变化，请选择与原报告来源相同的资料。</p>
            <p v-if="!baselineJob" class="field-hint">这份报告没有关联的原任务，暂时无法从此处复审。</p>
            <p v-else-if="loading" class="field-hint">正在核对原任务与可用于复审的资料…</p>
            <template v-else-if="baseline">
              <label for="report-recheck-source">新的固定资料</label>
              <select id="report-recheck-source" v-model="recheckSnapshot" :disabled="busy || !!recheckMutation.pendingBody || !sourceOptions.length">
                <option value="">选择重新采集或补充后的资料</option>
                <option v-for="item in sourceOptions" :key="item.id" :value="item.id">{{ sourceOption(item) }}</option>
              </select>
              <p v-if="!sourceOptions.length" class="field-hint">还没有同一范围的另一份资料。准备好资料后回到这份报告，点“重新读取”。</p>
              <UButton color="neutral" variant="outline" :disabled="busy || !!recheckMutation.pendingBody || !recheckSnapshot" @click="previewRecheck">预览复审计划</UButton>
            </template>
            <p v-if="recheckError" class="notice notice-error" role="alert">{{ recheckError }}</p>
            <div v-if="recheckPlan && !recheckMutation.pendingBody" class="notice recheck-plan">
        <h3>接受前核对本次复审</h3><p>已生成独立计划，有效至 {{ formatTime(recheckPlan.expires_at) }}；旧报告保持不变。</p>
        <dl class="fact-grid">
          <div><dt>原对象范围</dt><dd>{{ scopeLabel(recheckSource?.input.scope.boundary, recheckSource?.input.scope.direction) }} / {{ recheckPlan.request?.policy_scope_ref || '范围待核对' }}<template v-if="recheckPlan.request?.selection.kind === 'gateway_policy'"><br />NAT 网关：{{ recheckPlan.request.selection.gateway_ref || '网关待核对' }}</template><ul v-else-if="recheckPlan.request?.selection.asset_ids.length"><li v-for="id in recheckPlan.request.selection.asset_ids" :key="id">{{ id }}</li></ul><span v-else>对象待核对</span></dd></div>
          <div><dt>资料策略</dt><dd>{{ dataPolicyLabel(recheckPlan.request?.data_policy.mode || '') }}<template v-if="recheckSource"> · {{ sourceLabel(recheckSource.source_kind) }}</template><details v-if="recheckPlan.request?.data_policy.snapshot_id"><summary>查看资料编号</summary>{{ recheckPlan.request.data_policy.snapshot_id }}</details><template v-if="recheckSource"><br />资料时点 {{ formatTime(recheckSource.input.collected_at) }}</template></dd></div>
          <div><dt>执行模式</dt><dd>{{ recheckPlan.mode === 'rules_only' ? '仅运行确定性规则' : recheckPlan.mode === 'rules_and_agent' ? '规则后由受限模型补充' : '执行模式待核对' }}</dd></div>
          <div><dt>云读取</dt><dd>{{ recheckPlan.effect_ceiling?.allow_cloud_reads === false ? '本计划不允许新增云读取' : recheckPlan.effect_ceiling?.allow_cloud_reads === true ? '允许计划范围内的只读准备' : '云读取效果待核对' }}</dd></div>
          <div><dt>模型效果</dt><dd>{{ recheckPlan.effect_ceiling?.allow_model_requests === false ? '本计划不使用模型请求' : recheckPlan.effect_ceiling?.allow_model_requests === true ? '允许本次有界模型补充' : '模型请求效果待核对' }}</dd></div>
        </dl>
        <ul v-if="recheckPlan.gaps?.length || recheckPlan.warnings?.length" class="notice-list"><li v-for="item in [...(recheckPlan.gaps || []), ...(recheckPlan.warnings || [])]" :key="item">{{ conversationIssueLabel(item) }}</li></ul>
        <UButton :disabled="busy || Date.parse(recheckPlan.expires_at) <= Date.now()" @click="startRecheck">接受计划并启动复审</UButton>
            </div>
          </section>
          <article id="report-content" class="report-paper">
            <template v-if="publicJSON"><h2>云防火墙策略审计报告</h2><p class="notice">{{ publicJSON.qualification }}</p><dl class="fact-grid"><div><dt>评估时点</dt><dd>{{ formatTime(publicJSON.evaluation_at) }}</dd></div><div><dt>构造／采集时点</dt><dd>{{ formatTime(publicJSON.collected_at) }}</dd></div></dl><p class="section-description">{{ publicJSON.coverage?.complete ? '支持的查询范围已完整计算。' : '存在未穷尽或信息不足范围，不能把未发现当通过。' }}</p><div class="table-scroll"><table class="workspace-table"><thead><tr><th>检查</th><th>判定</th><th>公开解释</th><th>整改顺序</th></tr></thead><tbody><tr v-for="finding in publicJSON.findings ?? []" :key="finding.alias"><td>{{ finding.rule_id }}</td><td>{{ verdictLabel(finding.verdict) }}</td><td class="wrap-cell">{{ finding.explanation }}</td><td>{{ finding.remediation_priority }}</td></tr></tbody></table></div><details class="json-detail"><summary>查看完整固定 JSON</summary><pre>{{ content }}</pre></details></template>
            <template v-else>
              <template v-for="(line, index) in markdown.body" :key="index">
                <h2 v-if="line.kind === 'h2'">{{ line.text }}</h2>
                <h3 v-else-if="line.kind === 'h3'">{{ line.text }}</h3>
                <p v-else-if="line.kind === 'li'" class="report-bullet">• {{ line.text }}</p>
                <p v-else-if="line.text">{{ line.text }}</p>
              </template>
              <details v-if="markdown.evidence" class="json-detail"><summary>查看证据索引</summary><pre>{{ markdown.evidence }}</pre></details>
            </template>
          </article>
          <GuidancePanel surface="report" :report-id="selected.id" :job-id="baselineJob" :disabled="busy" />
        </template>
        <div v-else class="workspace-empty">
          <h2>{{ loading ? '正在读取报告' : routeAudit ? '等待本次审计的报告' : '选择一份已保存的报告' }}</h2>
          <p v-if="!loading">可直接下载历史版本，也可按最新审阅生成一份新版本。</p>
        </div>
      </div>
      <aside id="report-versions" class="report-list workspace-section">
        <h2>{{ routeAudit ? '本次审计的报告' : '已保存报告' }}</h2>
        <RouterLink v-for="report in reports" :key="report.id" :to="reportLocation(report.id)" :class="{ active: selected?.id === report.id }">
          <strong>{{ report.format === 'json' ? 'JSON 数据报告' : 'Markdown 报告' }}</strong>
          <span>{{ formatTime(report.created_at) }}</span>
          <small>固定 {{ report.reviews?.length ?? 0 }} 项审阅修订</small>
        </RouterLink>
        <p v-if="!reports.length" class="empty-inline">{{ loading ? '正在读取报告…' : routeAudit ? '本次审计尚无保存的报告。任务完成后可在这里重新读取。' : '运行一次审计后，报告会出现在这里。' }}</p>
        <UButton v-if="moreReports" color="neutral" variant="outline" :disabled="listingMore || loading" @click="loadMore">读取更多报告</UButton>
        <form class="generate-report" @submit.prevent="generate">
          <h3>导出新的报告版本</h3>
          <label v-if="!routeAudit && !selected || reportMutation.state === 'unsaved'">已保存结果
            <select v-model="auditID" :disabled="busy || loading || reportMutation.state === 'unsaved'">
              <option value="">选择审计结果</option>
              <option v-for="job in completed" :key="job.id" :value="job.result_ref">{{ formatTime(job.created_at) }} / {{ jobLabel(job.status) }}</option>
              <option v-if="auditID && !completed.some(job => job.result_ref === auditID)" :value="auditID">待核对请求的审计结果</option>
            </select>
          </label>
          <label>格式<select v-model="format" :disabled="busy || loading || reportMutation.state === 'unsaved'"><option value="markdown">Markdown 可读报告</option><option value="json">JSON 结构化报告</option></select></label>
          <p class="field-hint">新版本包含该次审计的最新本地审阅。已有版本仍可下载。</p>
          <UButton type="submit" :disabled="!auditID || busy || loading">{{ busy ? '生成中…' : reportMutation.state === 'unsaved' ? '核对上次报告生成结果' : '按最新审阅生成报告' }}</UButton>
        </form>
      </aside>
    </div>
  </div>
</template>
