<script setup lang="ts">
// A tooltip on Reka UI's Tooltip: wraps one element (an icon button, a
// shortened id, a truncated value) and shows text on hover and focus.
// A disabled button gets no hover, so a wrapper span carries it then.
// It takes the theme's colours, with an arrow at the thing it explains.
import { TooltipArrow, TooltipContent, TooltipPortal, TooltipProvider, TooltipRoot, TooltipTrigger } from 'reka-ui'

defineProps<{ text?: string; side?: 'top' | 'bottom' | 'left' | 'right' }>()
</script>

<template>
  <TooltipProvider v-if="text" :delay-duration="300">
    <TooltipRoot>
      <TooltipTrigger as-child><slot /></TooltipTrigger>
      <TooltipPortal>
        <TooltipContent class="tip" :side="side ?? 'top'" :side-offset="4">{{ text }}<TooltipArrow as-child
          ><svg class="tip-arrow" width="12" height="7" viewBox="0 0 12 7" aria-hidden="true"><path d="M0 0.5 L6 6.5 L12 0.5" /></svg
        ></TooltipArrow></TooltipContent>
      </TooltipPortal>
    </TooltipRoot>
  </TooltipProvider>
  <slot v-else />
</template>

<style>
.tip {
  z-index: 100;
  max-width: 360px;
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius);
  border: 1px solid var(--border-strong);
  background: var(--surface-2);
  color: var(--text);
  font-size: var(--text-base);
  line-height: var(--leading-base);
  box-shadow: var(--shadow-md);
  overflow-wrap: anywhere;
}
/* Sides only, no base: it covers the box's border where they meet. */
.tip-arrow {
  display: block;
  margin-top: -1px;
  fill: var(--surface-2);
  stroke: var(--border-strong);
}
</style>
