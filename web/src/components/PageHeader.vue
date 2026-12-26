<script setup lang="ts">
// The one page header (guides/gui.md): breadcrumbs from a section
// root, the title and its project chip, the actions on the right (secondary
// first, the primary last), and one line of metadata below.
import { RouterLink, type RouteLocationRaw } from 'vue-router'
import CutText from './CutText.vue'

defineProps<{
  title: string
  /** The project the page is about, as a chip after the title. */
  project?: string
  /** Section root first; the last item is the current page and isn't a link. */
  crumbs?: { label: string; to?: RouteLocationRaw; mono?: boolean }[]
  /** Keep the header in view while the page scrolls: for long forms, so Save is always at hand. */
  sticky?: boolean
}>()
</script>

<template>
  <header class="page-header" :class="{ sticky }">
    <nav v-if="crumbs?.length" class="crumbs" aria-label="Breadcrumbs">
      <template v-for="(c, i) in crumbs" :key="i">
        <span v-if="i" class="sep" aria-hidden="true">/</span>
        <RouterLink v-if="c.to && i < crumbs.length - 1" :to="c.to" :class="{ mono: c.mono }">{{ c.label }}</RouterLink>
        <span v-else :class="{ mono: c.mono }" :aria-current="i === crumbs.length - 1 ? 'page' : undefined"><CutText :text="c.label" :mono="c.mono" /></span>
      </template>
    </nav>
    <div class="head-row">
      <div class="title-line">
        <h1><slot name="title">{{ title }}</slot></h1>
        <span v-if="project" class="project-tag">{{ project }}</span>
        <slot name="after-title" />
      </div>
      <div v-if="$slots.actions" class="actions"><slot name="actions" /></div>
    </div>
    <div v-if="$slots.meta" class="meta"><slot name="meta" /></div>
  </header>
</template>

<style scoped>
.page-header {
  margin-bottom: var(--space-6);
}
.page-header.sticky {
  position: sticky;
  top: var(--mobile-bar-h);
  z-index: 10;
  padding: var(--space-3) 0;
  margin-top: calc(-1 * var(--space-3));
  background: var(--bg);
}
.crumbs {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--space-1);
  font-size: var(--text-sm);
  color: var(--muted);
  margin-bottom: var(--space-1);
  min-width: 0;
}
.crumbs a {
  color: var(--muted);
  text-decoration: none;
}
.crumbs a:hover {
  color: var(--text);
  text-decoration: underline;
}
/* The last one takes the rest of the line, so a long one is cut there. */
.crumbs [aria-current] {
  flex: 1 1 120px;
  min-width: 0;
  color: var(--text-2);
}
.head-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-4);
  flex-wrap: wrap;
}
.title-line {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
  flex-wrap: wrap;
}
.title-line .project-tag {
  margin-left: 0;
  vertical-align: baseline;
}
.actions {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex-wrap: wrap;
}
.meta {
  margin-top: var(--space-1);
  font-size: var(--text-sm);
  color: var(--muted);
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1) var(--space-3);
  align-items: center;
}
</style>
