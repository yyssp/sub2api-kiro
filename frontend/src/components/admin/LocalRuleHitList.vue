<template>
  <div class="space-y-3">
    <p v-if="truncated" class="text-xs text-amber-700" data-test="local-hits-truncated">{{ t('admin.riskControl.localRules.truncated') }}</p>
    <div v-for="(hit, index) in hits" :key="index" class="space-y-1 border-l-2 pl-3 text-sm" :class="hit.exempted ? 'border-emerald-300' : 'border-gray-300 dark:border-dark-600'" data-test="local-rule-hit">
      <p class="font-medium text-gray-800 dark:text-gray-200">{{ hit.name || hit.rule_id }} · {{ t(hit.exempted ? 'admin.riskControl.localRules.exempted' : `admin.riskControl.localRules.actions.${hit.action}`) }}</p>
      <p v-if="hit.name && hit.name !== hit.rule_id" class="font-mono text-xs text-gray-400">{{ hit.rule_id }}</p>
      <p class="text-xs text-gray-500">{{ t(`admin.riskControl.localRules.scopes.${hit.source}`) }} · {{ t('admin.riskControl.localRules.position', { message: hit.message_index, start: hit.start, end: hit.end }) }}</p>
      <pre class="whitespace-pre-wrap break-words font-mono text-xs text-gray-600 dark:text-gray-300">{{ hit.matched }}</pre>
    </div>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { LocalRuleHit } from '@/api/admin/riskControl'

defineProps<{ hits: LocalRuleHit[]; truncated?: boolean }>()
const { t } = useI18n()
</script>
