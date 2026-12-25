<script setup lang="ts">
import { projectID, projectName } from '../project'
// "Ask Minimill": the chief of staff's chat, a drawer on every page,
// about the page's project. Hidden for now: the
// workflow editor has its own chat.
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, type Conversation, type Project } from '../api'
import { applied, chiefProject, openInEditor, pageContext, rememberedProject, rememberProject } from '../chief'
import ChiefChat from './ChiefChat.vue'
import SelectBox from './SelectBox.vue'

const emit = defineEmits<{ close: [] }>()
const route = useRoute()
const router = useRouter()

const projects = ref<Project[]>([])
const project = ref('')
const conv = ref<Conversation>()
const error = ref<string>()

// The page's context goes only to its own project's conversation.
const sentContext = computed(() => (projectID(pageProjectName.value ?? '') === project.value ? pageContext.value : {}))

// The page's project: its ?project=, or the run's on a run page.
async function pageProject(): Promise<string | undefined> {
  if (typeof route.query.project === 'string') return route.query.project
  if (route.path.startsWith('/runs/') && typeof route.params.id === 'string') {
    try {
      return (await api.run(route.params.id)).data.run.project
    } catch {
      return undefined
    }
  }
  return undefined
}

// The project of the page on screen, if it has one.
const pageProjectName = ref<string>()

async function pick() {
  pageProjectName.value = await pageProject()
  const p = chiefProject(pageProjectName.value, rememberedProject(), projects.value)
  if (p !== project.value) project.value = p
}

watch(project, (p) => {
  conv.value = undefined
  if (p) rememberProject(p)
})
watch(() => route.fullPath, pick)

function openProposal(id: string) {
  const m = conv.value?.messages.find((x) => x.id === id)
  if (m?.proposal) void router.push(openInEditor(project.value, m.proposal))
}

onMounted(async () => {
  try {
    projects.value = (await api.projects()).data
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  }
  await pick()
})

const usable = computed(() => projects.value.filter((p) => !p.broken))
</script>

<template>
  <aside class="drawer" aria-label="Ask Minimill" @keydown.esc="emit('close')">
    <header class="head">
      <strong>Ask Minimill</strong>
      <SelectBox v-if="usable.length > 1" v-model="project" aria-label="Project" :options="usable.map((p) => ({ value: p.id, label: p.name }))" />
      <span v-else-if="project" class="faint">{{ projectName(project) }}</span>
      <button class="close" aria-label="Close" @click="emit('close')">×</button>
    </header>
    <p v-if="error" class="error err">{{ error }}</p>
    <ChiefChat
      class="body"
      :project="project"
      :context="sentContext"
      @conversation="(c) => (conv = c)"
      @applied="(c) => ((conv = c), applied++)"
      @open="openProposal"
    >
      <template #empty>
        <p>Ask about this project's workflows, agents, settings and runs.</p>
        <p class="faint">
          It reads them, and the project's code, to explain what happened. It can propose changes; nothing changes until you apply one.
          Each message runs an agent on the project's runtime, which spends tokens.
        </p>
      </template>
    </ChiefChat>
  </aside>
</template>

<style scoped>
.drawer {
  display: flex;
  flex-direction: column;
  height: 100vh;
  background: var(--surface);
  border-left: 1px solid var(--border);
  box-sizing: border-box;
}
.head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-4);
  border-bottom: 1px solid var(--border);
}
.head :deep(.select-trigger) {
  padding: 2px var(--space-2);
  font-size: var(--text-base);
}
.close {
  margin-left: auto;
  border: none;
  background: none;
  font-size: var(--text-lg);
  line-height: 1;
  padding: 0 var(--space-1);
  color: var(--muted);
}
.body {
  flex: 1;
}
.err {
  margin: 0;
  padding: var(--space-2) var(--space-4);
  font-size: var(--text-base);
}
</style>
