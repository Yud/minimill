<script setup lang="ts">
// Run history: every run, newest first, filtered by project,
// workflow and status, kept live. A past run opens to the same run view as
// a live one.
import When from '../components/When.vue'
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, type Project, type Run } from '../api'
import PageHeader from '../components/PageHeader.vue'
import Pager from '../components/Pager.vue'
import Tip from '../components/Tip.vue'
import CutText from '../components/CutText.vue'
import StatusBadge from '../components/StatusBadge.vue'
import SelectBox from '../components/SelectBox.vue'
import { errorWords, readable, runLabel, shownStatus, took } from '../format'
import { useLive } from '../live'
import { pageFrom, pageOf } from '../pages'
import { projectID } from '../project'

const route = useRoute()
const router = useRouter()
const q = (k: string) => (typeof route.query[k] === 'string' ? (route.query[k] as string) : '')

const project = ref(q('project'))
const workflow = ref(q('workflow'))
const status = ref(q('status'))
const runs = ref<Run[]>([])
const projects = ref<Project[]>([])
const workflowNames = ref<string[]>([])

const statuses = ['queued', 'running', 'waiting', 'succeeded', 'failed', 'aborted', 'cancelled']

const { error, reload } = useLive(async () => {
  const [r, p] = await Promise.all([
    api.runs({ project: project.value, workflow: workflow.value, status: status.value }),
    projects.value.length ? Promise.resolve(undefined) : api.projects(),
  ])
  runs.value = r.data
  if (p) {
    projects.value = p.data
    project.value = projectID(project.value, p.data) // a link from before ids names it by name
  }
  // Workflows to filter by: the ones runs used, so old ones stay findable.
  const names = new Set([...workflowNames.value, ...r.data.map((x) => x.workflow)])
  workflowNames.value = [...names].sort()
  return r.lastEvent
})

// The page is in the address, so Back from a run returns to it. A new
// filter starts from the first page.
const shown = computed(() => pageOf(runs.value, pageFrom(route.query.page)))
const goToPage = (p: number) => router.replace({ query: { ...route.query, page: p > 1 ? String(p) : undefined } })

watch([project, workflow, status], () => {
  const query: Record<string, string> = {}
  if (project.value) query.project = project.value
  if (workflow.value) query.workflow = workflow.value
  if (status.value) query.status = status.value
  void router.replace({ query })
  void reload()
})

const filtered = computed(() => !!(project.value || workflow.value || status.value))
const goTo = (id: string) => router.push(`/runs/${encodeURIComponent(id)}`)
</script>

<template>
  <div class="page">
    <PageHeader title="Runs">
      <template #actions>
        <SelectBox v-model="project" aria-label="Project" :options="[{ value: '', label: 'All projects' }, ...projects.map((p) => ({ value: p.id, label: p.name }))]" />
        <SelectBox v-model="workflow" aria-label="Workflow" :options="[{ value: '', label: 'All workflows' }, ...workflowNames.map((w) => ({ value: w, label: w }))]" />
        <SelectBox v-model="status" aria-label="Status" :options="[{ value: '', label: 'Any status' }, ...statuses.map((s) => ({ value: s, label: readable(s) }))]" />
        <button v-if="filtered" class="quiet" @click="(project = ''), (workflow = ''), (status = '')">Clear</button>
      </template>
    </PageHeader>

    <p v-if="error" class="banner bad">Couldn't load runs: {{ error }}</p>

    <Pager :page="shown.page" :total="runs.length" @update:page="goToPage">
      <div class="card table-scroll">
        <p v-if="!runs.length" class="empty">{{ filtered ? 'No runs match.' : 'No runs yet.' }}</p>
        <table v-else class="runs">
          <thead>
            <tr>
              <th>Started</th>
              <th>Status</th>
              <th>Work</th>
              <th>Workflow · project</th>
              <th class="num">Took</th>
              <th>Result</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="r in shown.items" :key="r.id" tabindex="0" @click="goTo(r.id)" @keydown.enter="goTo(r.id)">
              <td class="faint when"><When :at="r.started_at ?? r.created_at" /></td>
              <td><StatusBadge :status="shownStatus(r)" /></td>
              <td class="work"><CutText mono :text="runLabel(r)" /></td>
              <td class="where">{{ r.workflow }} · {{ r.project_name || r.project }}</td>
              <td class="num tnum">{{ took(r.started_at ?? r.created_at, r.ended_at) }}</td>
              <td class="result">
                <Tip :text="r.error && !r.outcome ? r.error : undefined">
                  <span class="clip">{{ r.outcome ? readable(r.outcome) : r.error ? errorWords(r.error) : '' }}</span>
                </Tip>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </Pager>
  </div>
</template>

<style scoped>
.runs {
  width: 100%;
  border-collapse: collapse;
}
.runs th {
  text-align: left;
  font-weight: 500;
  color: var(--text-2);
  padding: var(--space-3) var(--space-4);
  border-bottom: 1px solid var(--border);
}
.runs td {
  padding: var(--space-3) var(--space-4);
  border-top: 1px solid var(--border);
  vertical-align: top;
}
.runs tr {
  cursor: pointer;
}
.runs tbody tr:hover td,
.runs tbody tr:focus-visible td {
  background: var(--sidebar);
}
.num {
  text-align: right;
}
.result {
  max-width: 360px;
}
.work {
  max-width: 280px;
}
.where {
  white-space: nowrap;
}
.clip {
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.when {
  white-space: nowrap;
}
</style>
