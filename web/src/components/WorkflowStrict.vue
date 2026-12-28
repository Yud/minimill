<script setup lang="ts">
// The workflow editor's "Run in strict mode" switch. It shows only when the
// project's strict mode is on, and is saved in the project's settings by
// workflow id. It applies to new runs; a run keeps the mode it started with.
import { onMounted, ref, watch } from 'vue'
import { api, type ProjectSettings, type WorkflowDef } from '../api'
import { runsStrict, strictDisabled, withStrict, workflowNotices } from '../strictOff'
import { toast } from '../toast'
import ToggleSwitch from './ToggleSwitch.vue'

const props = defineProps<{ project: string; id: string; root: string; workflows: Record<string, WorkflowDef> }>()

const settings = ref<ProjectSettings>()
const on = ref(true)
const busy = ref(false)

async function load() {
  try {
    settings.value = (await api.projectSettings(props.project)).data
    on.value = runsStrict({ ...settings.value.settings, strict: true }, props.id)
  } catch {
    settings.value = undefined // a hint; the Settings page shows errors
  }
}

async function change(next: boolean) {
  if (!settings.value || next === runsStrict({ ...settings.value.settings, strict: true }, props.id)) return
  busy.value = true
  try {
    settings.value = (await api.saveProjectSettings(props.project, withStrict(settings.value.settings, props.id, next), settings.value.hash)).data
  } catch (e) {
    toast(e instanceof Error ? e.message : String(e), 'bad')
    await load()
  } finally {
    busy.value = false
  }
}

onMounted(load)
watch(() => props.id, load)
watch(on, change)
</script>

<template>
  <div v-if="settings?.settings.strict === true && id" class="card pad strict-switch">
    <ToggleSwitch v-model="on" :disabled="busy || strictDisabled(on, settings.strict_unavailable)">
      <span class="field-label">Run in strict mode</span>
      <small v-if="settings.strict_unavailable" class="field-help">{{ settings.strict_unavailable }}</small>
      <small v-else class="field-help">Applies to new runs, and to the workflows this one calls. Runs already started keep their mode.</small>
      <small v-for="notice in workflowNotices(settings.strict_notices, root, workflows)" :key="notice" class="field-help">{{ notice }}</small>
    </ToggleSwitch>
  </div>
</template>
