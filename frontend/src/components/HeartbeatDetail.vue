<!--
  Copyright 2026 Benjamin Touchard (kOlapsis)
  SPDX-License-Identifier: Apache-2.0
-->

<script setup lang="ts">
import { computed, ref, onMounted } from 'vue'
import {
  getHeartbeat,
  listExecutions,
  rotatePingToken,
  updateHeartbeat,
  type CreateHeartbeatInput,
  type HeartbeatDetailResponse,
  type HeartbeatExecution,
} from '@/services/heartbeatApi'
import { ApiError } from '@/services/apiFetch'
import HeartbeatStatusBadge from './HeartbeatStatusBadge.vue'
import HeartbeatSnippets from './HeartbeatSnippets.vue'
import HeartbeatGantt from './HeartbeatGantt.vue'
import HeartbeatForm from './HeartbeatForm.vue'
import type { HeartbeatTimelineEntry } from './HeartbeatGantt.vue'
import { formatInterval } from '@/utils/scheduleFormat'
import { useConfirm } from '@/composables/useConfirm'
import UiButton from './ui/UiButton.vue'
import DisclosureButton from './ui/DisclosureButton.vue'
import { groupExecutions } from '@/utils/executionSeries'

const TIMELINE_HOURS = 48
const EXECUTION_PAGE = 500 // the API's largest page

const props = defineProps<{
  heartbeatId: string
}>()

const emit = defineEmits<{
  close: []
  refresh: []
}>()

const detail = ref<HeartbeatDetailResponse | null>(null)
const executions = ref<HeartbeatExecution[]>([])
const loading = ref(true)
const expandedPayload = ref<string | null>(null)
const expandedSeries = ref<string | null>(null)
const rotating = ref(false)
const rotateError = ref<string | null>(null)
const editing = ref(false)
const saving = ref(false)
const saveError = ref<string | null>(null)
const confirm = useConfirm()

onMounted(async () => {
  try {
    const [detailRes, execRes] = await Promise.all([
      getHeartbeat(props.heartbeatId),
      listExecutions(props.heartbeatId, { limit: EXECUTION_PAGE }),
    ])
    detail.value = detailRes
    executions.value = execRes.executions || []
  } finally {
    loading.value = false
  }
})

async function handleRotate() {
  const ok = await confirm({
    title: 'Rotate ping token',
    message: 'The current ping URL stops working at once. Every job that pings it must switch to the new URL.',
    confirmLabel: 'Rotate',
    destructive: true,
  })
  if (!ok) return
  rotating.value = true
  rotateError.value = null
  try {
    const heartbeat = await rotatePingToken(props.heartbeatId)
    const { snippets } = await getHeartbeat(props.heartbeatId)
    detail.value = { heartbeat, snippets }
    emit('refresh')
  } catch (e) {
    rotateError.value = e instanceof Error ? e.message : 'Failed to rotate ping token'
    // the panel keeps showing the current token
  } finally {
    rotating.value = false
  }
}

async function handleSave(data: CreateHeartbeatInput) {
  saving.value = true
  saveError.value = null
  try {
    const heartbeat = await updateHeartbeat(props.heartbeatId, data)
    detail.value = { ...detail.value, heartbeat }
    editing.value = false
    emit('refresh')
  } catch (e) {
    if (e instanceof ApiError && e.status === 404) saveError.value = 'This heartbeat no longer exists.'
    else saveError.value = e instanceof Error ? e.message : 'Failed to save the heartbeat'
  } finally {
    saving.value = false
  }
}

function formatTime(iso: string | undefined): string {
  if (!iso) return '-'
  return new Date(iso).toLocaleString()
}

function formatDuration(ms: number | undefined): string {
  if (ms === undefined || ms === null) return '-'
  if (ms < 1000) return `${ms}ms`
  return `${(ms / 1000).toFixed(1)}s`
}

const execTime = (exec: HeartbeatExecution) => exec.completed_at ?? exec.started_at

const recentExecutions = computed(() => {
  const since = Date.now() - TIMELINE_HOURS * 3_600_000
  return executions.value.filter(e => new Date(execTime(e) ?? 0).getTime() >= since || e.outcome === 'in_progress')
})

// shortcut: a full page may not reach back 48h (interval under ~6 min), the timeline then spans what was loaded; add a since filter to the API to lift it
const timelineHours = computed(() => {
  const oldest = executions.value[executions.value.length - 1]
  if (executions.value.length < EXECUTION_PAGE || !oldest) return TIMELINE_HOURS
  const hours = Math.ceil((Date.now() - new Date(execTime(oldest) ?? 0).getTime()) / 3_600_000)
  return Math.max(1, Math.min(TIMELINE_HOURS, hours))
})

const history = computed(() => groupExecutions(recentExecutions.value))

const columns = computed(() => ({
  started: recentExecutions.value.some(e => e.started_at),
  duration: recentExecutions.value.some(e => e.duration_ms != null),
  exit: recentExecutions.value.some(e => e.exit_code != null),
  payload: recentExecutions.value.some(e => e.payload),
}))

const columnCount = computed(() => 2 + Object.values(columns.value).filter(Boolean).length)

function averageDuration(series: HeartbeatExecution[]): number | undefined {
  const durations = series.flatMap(e => (e.duration_ms != null ? [e.duration_ms] : []))
  if (durations.length === 0) return undefined
  return Math.round(durations.reduce((a, b) => a + b, 0) / durations.length)
}

function outcomeStyle(outcome: string) {
  return outcomeColors[outcome] ?? { background: 'var(--mnt-bg-elevated)', color: 'var(--mnt-text-secondary)' }
}

function buildGanttEntries(): HeartbeatTimelineEntry[] {
  // Build timeline entries from executions if available
  if (!detail.value || recentExecutions.value.length === 0) return []

  const hb = detail.value.heartbeat
  const grace = hb.grace_seconds || 0

  return recentExecutions.value.map(exec => {
    const expectedAt = exec.started_at ?? ''
    const graceDeadline = new Date(new Date(expectedAt || 0).getTime() + grace * 1000).toISOString()
    const receivedAt = exec.completed_at || exec.started_at || null

    let status: 'on-time' | 'late' | 'missed' = 'on-time'
    if (exec.outcome === 'timeout' || !exec.completed_at) {
      status = 'missed'
    } else if (exec.outcome === 'failure') {
      status = 'late'
    }

    return {
      expectedAt,
      receivedAt,
      graceDeadline,
      status,
      duration: exec.duration_ms ?? null,
    }
  })
}

const outcomeColors: Record<string, { background: string; color: string }> = {
  success: { background: 'var(--mnt-status-ok-bg)', color: 'var(--mnt-status-ok)' },
  failure: { background: 'var(--mnt-status-down-bg)', color: 'var(--mnt-status-down)' },
  timeout: { background: 'var(--mnt-status-warn-bg)', color: 'var(--mnt-status-warn)' },
  in_progress: { background: 'rgba(59, 130, 246, 0.15)', color: 'var(--mnt-accent)' },
}
</script>

<template>
  <div class="h-full overflow-y-auto p-5">
    <div class="mb-4 flex items-center justify-between">
      <h2 class="text-lg font-bold" style="color: var(--mnt-text-primary)">
        {{ detail?.heartbeat.name || 'Loading...' }}
      </h2>
      <div class="flex items-center gap-2">
        <UiButton v-if="detail && !editing" variant="secondary" size="sm" @click="saveError = null; editing = true">
          Edit
        </UiButton>
        <UiButton variant="ghost" size="sm" @click="emit('close')">
          Close
        </UiButton>
      </div>
    </div>

    <div v-if="loading" class="py-8 text-center" style="color: var(--mnt-text-muted)">Loading...</div>

    <template v-else-if="detail">
      <div
        v-if="editing"
        class="mb-6 rounded-lg border p-3"
        style="background: var(--mnt-bg-elevated); border-color: var(--mnt-border-subtle)"
      >
        <HeartbeatForm
          :initial="detail.heartbeat"
          submit-label="Save"
          :busy="saving"
          :error="saveError"
          @submit="handleSave"
          @cancel="editing = false"
        />
      </div>

      <!-- Status overview -->
      <div class="mb-6 flex flex-wrap items-center gap-4 text-sm">
        <HeartbeatStatusBadge :status="detail.heartbeat.status" />
        <span style="color: var(--mnt-text-muted)">
          Last ping: {{ formatTime(detail.heartbeat.last_ping_at) }}
        </span>
        <span v-if="detail.heartbeat.last_duration_ms" style="color: var(--mnt-text-muted)">
          Duration: {{ formatDuration(detail.heartbeat.last_duration_ms) }}
        </span>
        <span v-if="detail.heartbeat.last_exit_code !== undefined" style="color: var(--mnt-text-muted)">
          Exit: {{ detail.heartbeat.last_exit_code }}
        </span>
      </div>

      <!-- Schedule explanation -->
      <div
        v-if="detail.heartbeat.interval_seconds"
        class="mb-6 rounded-lg border p-3"
        style="background: var(--mnt-bg-elevated); border-color: var(--mnt-border-subtle)"
      >
        <p class="text-sm" style="color: var(--mnt-text-secondary)">
          <span class="font-medium" style="color: var(--mnt-text-primary)">Schedule:</span>
          {{ formatInterval(detail.heartbeat.interval_seconds) }}
          <span v-if="detail.heartbeat.grace_seconds">
            ({{ detail.heartbeat.grace_seconds }}s grace period)
          </span>
        </p>
        <p v-if="detail.heartbeat.next_deadline_at" class="mt-1 text-xs" style="color: var(--mnt-text-muted)">
          Next expected: {{ formatTime(detail.heartbeat.next_deadline_at) }}
        </p>
      </div>

      <!-- Ping URL -->
      <div
        class="mb-6 rounded-lg p-3"
        style="background: var(--mnt-bg-elevated)"
      >
        <div class="mb-1 flex items-center justify-between gap-2">
          <p class="text-xs font-medium" style="color: var(--mnt-text-muted)">Ping URL</p>
          <UiButton variant="ghost" size="sm" :loading="rotating" @click="handleRotate">
            Rotate token
          </UiButton>
        </div>
        <p v-if="rotateError" class="mb-2 text-xs" style="color: var(--mnt-status-down)">{{ rotateError }}</p>
        <code class="block break-all text-sm" style="color: var(--mnt-text-primary)">
          /ping/{{ detail.heartbeat.ping_token }}
        </code>
      </div>

      <!-- Gantt Timeline -->
      <div class="mb-6">
        <HeartbeatGantt :entries="buildGanttEntries()" :hours="timelineHours" />
      </div>

      <!-- Snippets -->
      <HeartbeatSnippets
        v-if="detail.snippets"
        :snippets="detail.snippets"
        class="mb-6"
      />

      <!-- Execution history -->
      <div>
        <h3 class="mb-3 text-sm font-semibold" style="color: var(--mnt-text-primary)">Execution History ({{ timelineHours }}h)</h3>
        <div v-if="history.length === 0" class="py-4 text-center text-sm" style="color: var(--mnt-text-muted)">
          No executions in this period
        </div>
        <div v-else class="overflow-x-auto">
          <table class="w-full text-left text-sm">
            <thead>
              <tr class="border-b text-xs" style="border-color: var(--mnt-border-default); color: var(--mnt-text-muted)">
                <th v-if="columns.started" class="pb-2 pr-4">Started</th>
                <th class="pb-2 pr-4">Completed</th>
                <th v-if="columns.duration" class="pb-2 pr-4">Duration</th>
                <th v-if="columns.exit" class="pb-2 pr-4">Exit</th>
                <th class="pb-2 pr-4">Outcome</th>
                <th v-if="columns.payload" class="pb-2">Payload</th>
              </tr>
            </thead>
            <tbody v-for="series in history" :key="series[0]!.id">
              <tr v-if="series.length > 1" class="border-b" style="border-color: var(--mnt-border-subtle)">
                <td :colspan="columns.started ? 2 : 1" class="pr-4" style="color: var(--mnt-text-secondary)">
                  <DisclosureButton
                    :expanded="expandedSeries === series[0]!.id"
                    @toggle="expandedSeries = expandedSeries === series[0]!.id ? null : series[0]!.id"
                  >
                    {{ formatTime(execTime(series[series.length - 1]!)) }} → {{ formatTime(execTime(series[0]!)) }}
                  </DisclosureButton>
                </td>
                <td v-if="columns.duration" class="py-2 pr-4" style="color: var(--mnt-text-secondary)">
                  {{ averageDuration(series) === undefined ? '-' : 'avg ' + formatDuration(averageDuration(series)) }}
                </td>
                <td v-if="columns.exit" class="py-2 pr-4" style="color: var(--mnt-text-muted)">-</td>
                <td class="py-2 pr-4">
                  <span class="inline-flex whitespace-nowrap rounded-full px-2 py-0.5 text-xs font-medium" :style="outcomeStyle('success')">
                    success × {{ series.length }}
                  </span>
                </td>
                <td v-if="columns.payload" class="py-2" style="color: var(--mnt-text-muted)">-</td>
              </tr>
              <template v-if="series.length === 1 || expandedSeries === series[0]!.id">
                <template v-for="exec in series" :key="exec.id">
                  <tr class="border-b" style="border-color: var(--mnt-border-subtle)">
                    <td v-if="columns.started" class="py-2 pr-4" style="color: var(--mnt-text-secondary)">{{ formatTime(exec.started_at) }}</td>
                    <td class="py-2 pr-4" :class="{ 'pl-6': series.length > 1 }" style="color: var(--mnt-text-secondary)">{{ formatTime(exec.completed_at) }}</td>
                    <td v-if="columns.duration" class="py-2 pr-4" style="color: var(--mnt-text-secondary)">{{ formatDuration(exec.duration_ms) }}</td>
                    <td v-if="columns.exit" class="py-2 pr-4" style="color: var(--mnt-text-secondary)">{{ exec.exit_code ?? '-' }}</td>
                    <td class="py-2 pr-4">
                      <span class="inline-flex rounded-full px-2 py-0.5 text-xs font-medium" :style="outcomeStyle(exec.outcome)">
                        {{ exec.outcome }}
                      </span>
                    </td>
                    <td v-if="columns.payload" class="py-2">
                      <UiButton
                        v-if="exec.payload"
                        variant="ghost"
                        size="sm"
                        class="!min-h-0 p-0 text-mnt-accent"
                        @click="expandedPayload = expandedPayload === exec.id ? null : exec.id"
                      >
                        {{ expandedPayload === exec.id ? 'Hide' : 'Show' }}
                      </UiButton>
                      <span v-else style="color: var(--mnt-text-muted)">-</span>
                    </td>
                  </tr>
                  <tr v-if="exec.payload && expandedPayload === exec.id">
                    <td :colspan="columnCount" class="py-2">
                      <pre
                        class="max-h-40 overflow-auto rounded-lg p-2 font-mono text-xs"
                        style="background: var(--mnt-bg-elevated); color: var(--mnt-text-secondary)"
                      >{{ exec.payload }}</pre>
                    </td>
                  </tr>
                </template>
              </template>
            </tbody>
          </table>
        </div>
      </div>
    </template>
  </div>
</template>
