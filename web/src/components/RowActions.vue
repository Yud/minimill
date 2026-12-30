<script setup lang="ts">
// A list row's actions, shown as icons or in a More menu.
import { MoreHorizontal } from 'lucide-vue-next'
import { DropdownMenuContent, DropdownMenuItem, DropdownMenuPortal, DropdownMenuRoot, DropdownMenuSeparator, DropdownMenuTrigger } from 'reka-ui'
import type { Component } from 'vue'
import type { RouteLocationRaw } from 'vue-router'
import Tip from './Tip.vue'

export interface RowAction {
  label: string
  icon?: Component
  danger?: boolean
  /** The inline button's colour classes; slate blue without it. */
  look?: string
  disabled?: boolean
  /** Why it's disabled, shown after the label. */
  reason?: string
  onSelect?: () => void
  /** A page it goes to: an inline link instead of a button. */
  to?: RouteLocationRaw
}

const props = defineProps<{ items: RowAction[]; label: string; inline?: boolean }>()
const safe = () => props.items.filter((a) => !a.danger)
const risky = () => props.items.filter((a) => a.danger)
</script>

<template>
  <div class="row-actions" @click.stop>
    <template v-if="inline">
      <Tip v-for="a in items" :key="a.label" :text="a.reason || a.label">
        <RouterLink v-if="a.to" class="button icon-only" :class="a.look ?? 'tint tint-waiting'" :to="a.to" :aria-label="`${a.label} ${label}`">
          <component :is="a.icon" :size="16" aria-hidden="true" />
        </RouterLink>
        <button v-else type="button" class="icon-only" :class="a.danger ? 'negative' : (a.look ?? 'tint tint-waiting')" :aria-label="`${a.label} ${label}`" :disabled="a.disabled" @click="a.onSelect">
          <component :is="a.icon" :size="16" aria-hidden="true" />
        </button>
      </Tip>
    </template>
    <DropdownMenuRoot v-else-if="items.length">
      <Tip text="More actions">
        <DropdownMenuTrigger class="icon" :aria-label="`More actions for ${label}`">
          <MoreHorizontal :size="16" aria-hidden="true" />
        </DropdownMenuTrigger>
      </Tip>
      <DropdownMenuPortal>
        <DropdownMenuContent class="menu" align="end" :side-offset="4">
          <DropdownMenuItem v-for="a in safe()" :key="a.label" class="menu-item" :disabled="a.disabled" @select="a.onSelect">
            <component :is="a.icon" v-if="a.icon" :size="14" aria-hidden="true" />
            <span>{{ a.label }}</span>
            <span v-if="a.disabled && a.reason" class="menu-reason">{{ a.reason }}</span>
          </DropdownMenuItem>
          <DropdownMenuSeparator v-if="safe().length && risky().length" class="menu-sep" />
          <DropdownMenuItem v-for="a in risky()" :key="a.label" class="menu-item danger" :disabled="a.disabled" @select="a.onSelect">
            <component :is="a.icon" v-if="a.icon" :size="14" aria-hidden="true" />
            <span>{{ a.label }}</span>
            <span v-if="a.disabled && a.reason" class="menu-reason">{{ a.reason }}</span>
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenuPortal>
    </DropdownMenuRoot>
  </div>
</template>

<style>
.row-actions {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex: none;
}
</style>
