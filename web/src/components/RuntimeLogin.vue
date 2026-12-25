<script setup lang="ts">
// A runtime's model login for strict mode, in the project's settings: its
// type, and a reference to where you keep it. It's never typed here. Which
// logins a runtime takes comes from the API (GET /api/setup).
import { computed } from 'vue'
import type { LoginKind } from '../api'
import { loginStores, type LoginForm } from '../settings'
import Field from './Field.vue'
import SelectBox from './SelectBox.vue'

const props = defineProps<{
  runtime: string
  /** The logins the runtime takes. */
  kinds: LoginKind[]
  /** The login's fields; edited in place. */
  form: LoginForm
  /** Outer settings give it a login this project doesn't replace. */
  inherited?: boolean
  /** The project's default runtime, so its agents use it. */
  needed?: boolean
  error?: string
}>()

const help = computed(() => props.kinds.find((k) => k.kind === props.form.kind)?.help)
const missing = computed(() => props.needed && !props.form.ref.trim() && !props.inherited)
const store = computed(() => loginStores.find((x) => x.value === props.form.refStore)!)
</script>

<template>
  <div class="login" role="group" :aria-label="`Model login for ${runtime}`">
    <div class="login-head">
      <strong>Model login for {{ runtime }}</strong>
      <span v-if="inherited && !form.ref.trim()" class="faint">Status: set outside this project</span>
    </div>
    <p v-if="missing" class="warning">Strict mode runs fail without this login.</p>
    <div class="login-grid">
      <Field label="Login type" :help="help" tag="div">
        <SelectBox v-model="form.kind" aria-label="Login type" :options="kinds.map((k) => ({ value: k.kind, label: k.label }))" />
      </Field>
      <Field label="Kept in" tag="div">
        <SelectBox v-model="form.refStore" aria-label="Kept in" :options="loginStores.map((x) => ({ value: x.value, label: x.label }))" />
      </Field>
    </div>
    <Field label="Where Minimill finds it" :error="error">
      <input v-model="form.ref" class="mono" />
      <template #help>
        <template v-if="form.refStore === 'keychain'">
          For example: <code>keychain://minimill/{{ runtime }}</code>. On a Mac, add it with
          <code>security add-generic-password -s minimill -a {{ runtime }} -w</code>, which asks for the token.
        </template>
        <template v-else>Format: {{ store.format }}{{ store.help ? `. ${store.help}` : '' }}</template>
      </template>
    </Field>
  </div>
</template>

<style scoped>
.login {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  margin-top: var(--space-5);
  padding-top: var(--space-5);
  border-top: 1px solid var(--border);
}
.login-head {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}
.warning {
  margin: 0;
  color: var(--you);
}
.login-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: var(--space-3) var(--space-5);
}
@media (max-width: 767px) {
  .login-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
