<script setup lang="ts">
// One connector in a project's settings, on its Connectors page and in
// setup: whether the project configures it,
// the settings fields its manifest asks for, and how Minimill signs in: a
// token you paste (with the manifest's exact steps for making one, saved
// in the project's .env file in ~/.minimill or the system keychain), a
// login you already have, or a reference to where you keep the token. A
// test once it's saved. A connector whose manifest has no auth needs no
// login: its form has no sign-in.
import Tip from './Tip.vue'
import { CollapsibleContent, CollapsibleRoot, CollapsibleTrigger, RadioGroupIndicator, RadioGroupItem, RadioGroupRoot } from 'reka-ui'
import { ChevronRight, ExternalLink, ListChecks } from 'lucide-vue-next'
import { computed, ref } from 'vue'
import { api, type ConnectorKind, type TestResult } from '../api'
import { credentialRef, needsLogin, refProblem, refStores, runTest, savedByMinimill, type ConnectorForm } from '../settings'
import CheckBox from './CheckBox.vue'
import Field from './Field.vue'
import SelectBox from './SelectBox.vue'

const props = defineProps<{
  project: string
  kind: ConnectorKind
  /** The form's fields for this connector; edited in place. */
  form: ConnectorForm
  /** Where it's set when the project doesn't set it: a folder, '/' for your settings. */
  inherited?: string
  /** The project's saved settings configure it. */
  saved?: boolean
  /** Offer a test: it's configured, and nothing is waiting to be saved. */
  testable?: boolean
  /** Why it can't be tested yet. */
  untestable?: string
  problems?: Record<string, string>
}>()

const result = ref<TestResult | 'running'>()
async function test() {
  result.value = 'running'
  result.value = await runTest(() => api.testConnector(props.project, props.kind.name))
}

const cred = computed(() => props.kind.credential)
const login = computed(() => needsLogin(props.kind))
const basic = computed(() => props.kind.config.filter((f) => !f.advanced))
const advanced = computed(() => props.kind.config.filter((f) => f.advanced))
const moreOpen = ref(advanced.value.some((f) => props.form.config[f.key]))

// A problem shows once you've touched the sign-in, not on an empty form.
const touched = ref(false)
const credProblem = computed(() => (touched.value ? props.problems?.[`${props.kind.name}.credential`] : undefined))

const envName = computed(() => cred.value.env_name || `${props.kind.name.toUpperCase().replace(/-/g, '_')}_TOKEN`)
/** Where the token Minimill saved is, in words. */
const savedWhere = computed(() => {
  const r = credentialRef(props.form, props.kind)
  if (!r || !savedByMinimill(r)) return ''
  if (r.startsWith('keychain://')) return 'your system keychain'
  const [path, name] = r.slice('dotenv://'.length).split('#')
  return `${path} as ${name}`
})
const refStore = computed(() => refStores.find((x) => x.value === props.form.refStore) ?? refStores[0]!)
/** The reference's format, then what else helps to find it. */
const refHelp = computed(() => `Format: ${refStore.value.format}` + (refStore.value.help ? `. ${refStore.value.help}` : ''))
const refOptions = refStores.map((x) => ({ value: x.value, label: x.label }))
// The reference's problem for the store chosen, once you've typed one.
const refError = computed(() => (props.form.ref.trim() ? refProblem(props.form.ref, props.form.refStore) : credProblem.value))
const stores = computed(() => [
  { value: 'dotenv' as const, label: "This project's .env file" },
  { value: 'keychain' as const, label: 'Your system keychain' },
])

/** A step's text, with its URLs as links. */
function parts(step: string): { text: string; url?: string }[] {
  return step.split(/(https?:\/\/[^\s,)]+[^\s,).])/).map((t, i) => (i % 2 ? { text: t, url: t } : { text: t }))
}
</script>

<template>
  <div class="connector">
    <div class="head">
      <CheckBox v-model="form.enabled" class="check"><strong>{{ kind.label }}</strong></CheckBox>
      <span v-if="saved" class="tag">Status: set for this project</span>
      <span v-else-if="inherited" class="faint">Status: set in {{ inherited === '/' ? 'your settings' : `a folder config at ${inherited}` }}</span>
      <span v-else-if="form.enabled" class="faint">Status: not saved yet</span>
      <span class="spacer" />
      <Tip v-if="testable || untestable" :text="untestable">
        <span class="tip-wrap">
          <button class="small" :disabled="result === 'running' || !!untestable" @click="test">
            {{ result === 'running' ? 'Testing…' : 'Test' }}
          </button>
        </span>
      </Tip>
    </div>
    <p v-if="result && result !== 'running'" :class="result.ok ? 'ok' : 'error'">{{ result.ok ? (result.account ? `Connected as ${result.account}.` : login ? 'Connected.' : 'Working.') : result.error }}</p>

    <div v-if="form.enabled" class="body">
      <div v-if="basic.length || (login && cred.username)" class="grid">
        <Field v-for="f in basic" :key="f.key" :label="f.label" :help="f.help" :error="problems?.[`${kind.name}.config.${f.key}`]">
          <input v-model="form.config[f.key]" class="mono" />
        </Field>
        <Field v-if="login && cred.username" :label="cred.username.label" :help="cred.username.help">
          <input v-model="form.username" />
        </Field>
      </div>

      <section v-if="login" class="signin">
        <h4>How Minimill signs in to {{ kind.label }}</h4>
        <RadioGroupRoot v-model="form.how" class="choices" @update:model-value="touched = false">
          <RadioGroupItem value="token" class="choice">
            <span class="radio"><RadioGroupIndicator class="dot" /></span>
            <span>Paste a token <small class="faint">{{ cred.help }}</small></span>
          </RadioGroupItem>
          <RadioGroupItem v-if="cred.login" value="login" class="choice">
            <span class="radio"><RadioGroupIndicator class="dot" /></span>
            <span>{{ cred.login.label }}</span>
          </RadioGroupItem>
          <RadioGroupItem value="ref" class="choice">
            <span class="radio"><RadioGroupIndicator class="dot" /></span>
            <span>I keep the token somewhere else</span>
          </RadioGroupItem>
        </RadioGroupRoot>

        <div v-if="form.how === 'token'" class="how">
          <p v-if="savedWhere" class="faint">Saved in {{ savedWhere }}. Paste a new token to replace it.</p>
          <div class="grid">
            <Field label="Token" :error="credProblem">
              <input v-model="form.token" type="password" autocomplete="off" @blur="touched = true" />
            </Field>
            <Field label="Save it in" tag="div">
              <SelectBox v-model="form.store" aria-label="Save it in" :options="stores" />
              <small v-if="form.store === 'dotenv'" class="field-help">
                Saved in ~/.minimill/projects/{{ project }}/.env as <code>{{ envName }}</code>.
              </small>
            </Field>
          </div>
          <div v-if="cred.steps?.length" class="banner info steps-box">
            <p class="steps-title"><ListChecks :size="15" aria-hidden="true" /> How to generate a token</p>
            <ol class="steps">
              <li v-for="(s, i) in cred.steps" :key="i">
                <template v-for="(pt, j) in parts(s)" :key="j">
                  <a v-if="pt.url" :href="pt.url" target="_blank" rel="noopener noreferrer">{{ pt.text }}</a>
                  <template v-else>{{ pt.text }}</template>
                </template>
              </li>
            </ol>
            <a v-if="cred.token_url" class="button small open" :href="cred.token_url" target="_blank" rel="noopener noreferrer">
              Open the token page <ExternalLink :size="13" aria-hidden="true" />
            </a>
          </div>
        </div>

        <div v-else-if="form.how === 'login' && cred.login" class="how">
          <Field :label="cred.login.account.label" :error="credProblem" :help="cred.login.help" class="narrow">
            <input v-model="form.account" class="mono" @blur="touched = true" />
          </Field>
        </div>

        <div v-else class="how">
          <div class="grid ref">
            <Field label="Kept in" tag="div">
              <SelectBox v-model="form.refStore" aria-label="Kept in" :options="refOptions" />
            </Field>
            <Field label="Where Minimill finds the token" :error="refError && (touched || form.ref.trim()) ? refError : undefined" :help="refHelp">
              <input v-model="form.ref" class="mono" @blur="touched = true" />
            </Field>
          </div>
        </div>
      </section>

      <CollapsibleRoot v-if="advanced.length" v-model:open="moreOpen" class="more">
        <CollapsibleTrigger class="more-trigger">
          <ChevronRight :size="14" class="chev" aria-hidden="true" /> More options
        </CollapsibleTrigger>
        <CollapsibleContent class="grid">
          <Field v-for="f in advanced" :key="f.key" :label="f.label" :help="f.help" :error="problems?.[`${kind.name}.config.${f.key}`]">
            <input v-model="form.config[f.key]" class="mono" />
          </Field>
        </CollapsibleContent>
      </CollapsibleRoot>
    </div>
  </div>
</template>

<style scoped>
.connector {
  padding: var(--space-4) var(--space-5);
}
.head {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}
.check {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}
.tag {
  font-size: var(--text-sm);
  padding: 0 var(--space-2);
  border-radius: 999px;
  background: var(--ok-bg);
  color: var(--ok);
}
.spacer {
  flex: 1;
}
p {
  margin: var(--space-2) 0 0;
}
.ok {
  color: var(--ok);
}
.body {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  margin-top: var(--space-3);
}
.grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: var(--space-3) var(--space-5);
}
.ref {
  grid-template-columns: minmax(180px, 1fr) 2fr;
}
.narrow {
  max-width: 50%;
}
.signin h4 {
  margin: 0;
  font-size: var(--text-base);
}
.choices {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  margin: var(--space-2) 0 0;
}
.choice {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  text-align: left;
  padding: var(--space-2) var(--space-3);
}
.choice[data-state='checked'] {
  border-color: var(--text);
}
.radio {
  width: 14px;
  height: 14px;
  border-radius: 999px;
  border: 1px solid var(--border-strong);
  display: grid;
  place-items: center;
  flex: none;
}
.dot {
  width: 8px;
  height: 8px;
  border-radius: 999px;
  background: var(--text);
}
.how {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  margin-top: var(--space-3);
}
.steps-box {
  margin: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}
.steps-title {
  font-weight: 600;
  margin: 0;
  display: flex;
  align-items: center;
  gap: var(--space-2);
}
.steps {
  margin: 0;
  padding-left: var(--space-5);
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}
.steps-box .open {
  text-decoration: none;
  color: var(--text);
  background: var(--surface);
}
.open {
  align-self: flex-start;
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
}
.more-trigger {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  border: none;
  background: none;
  padding: var(--space-1) 0;
  color: var(--muted);
}
.more[data-state='open'] .chev {
  transform: rotate(90deg);
}
.more :deep(.grid) {
  margin-top: var(--space-3);
}
@media (max-width: 767px) {
  .grid,
  .ref {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
