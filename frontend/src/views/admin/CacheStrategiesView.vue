<template>
  <AppLayout>
    <TablePageLayout>
      <template #filters>
        <div class="flex flex-col gap-3 lg:flex-row lg:items-center">
          <div class="relative w-full flex-1 sm:max-w-80">
            <Icon
              name="search"
              size="md"
              class="absolute left-3 top-1/2 -translate-y-1/2 text-gray-400 dark:text-dark-400"
            />
            <input
              v-model="searchQuery"
              type="search"
              class="input pl-10"
              :placeholder="t('admin.cacheStrategies.searchPlaceholder')"
              @keyup.enter="load"
            />
          </div>

          <Select v-model="filters.protocol" :options="platformFilterOptions" class="w-full sm:w-48" />
          <Select
            v-model="filters.kind"
            :options="kindFilterOptions"
            class="w-full sm:w-44"
            @update:model-value="load"
          />
          <Select
            v-model="filters.status"
            :options="statusFilterOptions"
            class="w-full sm:w-40"
            @update:model-value="load"
          />

          <div class="flex flex-1 items-center justify-end gap-2">
            <button
              type="button"
              class="btn btn-secondary"
              :title="t('admin.cacheStrategies.refresh')"
              :disabled="loading"
              @click="load"
            >
              <Icon
                name="refresh"
                size="md"
                :class="{ 'animate-spin': loading }"
              />
              <span class="sr-only">
                {{ t("admin.cacheStrategies.refresh") }}
              </span>
            </button>
            <button type="button" class="btn btn-primary" @click="openCreate">
              <Icon name="plus" size="md" class="mr-1" />
              {{ t("admin.cacheStrategies.create") }}
            </button>
          </div>
        </div>

        <div
          v-if="error"
          class="mt-3 border border-red-200 bg-red-50 px-4 py-3 text-sm text-red-700 dark:border-red-900/50 dark:bg-red-950/30 dark:text-red-300"
        >
          {{ error }}
        </div>
      </template>

      <template #table>
        <DataTable
          :columns="columns"
          :data="filteredItems"
          :loading="loading"
          :server-side-sort="false"
          default-sort-key="name"
          default-sort-order="asc"
        >
          <template #cell-name="{ row }">
            <div class="min-w-0">
              <div :title="row.name" class="max-w-lg truncate font-medium text-gray-900 dark:text-white">
                {{ row.name }}
              </div>
              <div
                v-if="row.description"
                class="mt-1 max-w-md truncate text-xs text-gray-500 dark:text-dark-400"
              >
                {{ row.description }}
              </div>
            </div>
          </template>

          <template #cell-protocol="{ row }">
            <span :class="['inline-flex items-center gap-1.5 rounded-full px-2.5 py-0.5 text-xs font-medium', platformBadgeLightClass(cacheStrategyProtocol(row.config))]">
              <PlatformIcon :platform="cacheStrategyProtocol(row.config)" size="xs" />
              {{ platformLabel(cacheStrategyProtocol(row.config)) }}
            </span>
          </template>

          <template #cell-kind="{ row }">
            <span
              class="badge"
              :class="
                row.config?.kind === 'disabled' ? 'badge-gray' : 'badge-primary'
              "
            >
              {{ kindLabel(row.config?.kind) }}
            </span>
          </template>

          <template #cell-usage_summary="{ row }">
            <div v-if="row.config.kind === 'usage_multiplier'" class="max-w-xs text-xs leading-5">
              {{ multiplierSummary(row.config) }}
            </div>
            <div v-else
              class="max-w-xs text-xs leading-5 text-gray-600 dark:text-gray-300"
            >
              <span class="font-medium">{{
                t("admin.cacheStrategies.usageSummaryInput")
              }}</span>
              ·
              {{ usageModeLabel(row.config.usage?.input?.mode) }}
              <span class="mx-1 text-gray-300 dark:text-dark-500">|</span>
              <span class="font-medium">{{
                t("admin.cacheStrategies.usageSummaryOutput")
              }}</span>
              ·
              {{ usageModeLabel(row.config.usage?.output?.mode) }}
              <span class="mx-1 text-gray-300 dark:text-dark-500">|</span>
              <span class="font-medium">{{
                t("admin.cacheStrategies.usageSummaryRead")
              }}</span>
              ·
              {{ usageModeLabel(row.config.usage?.cache_read?.mode) }}
              <span class="mx-1 text-gray-300 dark:text-dark-500">|</span>
              <span class="font-medium">{{
                t("admin.cacheStrategies.usageSummaryCreation")
              }}</span>
              ·
              {{ cacheStrategyProtocol(row.config) === "gemini" ? t("admin.cacheStrategies.protocols.noCreationShort") : usageModeLabel(row.config.usage?.cache_creation?.mode) }}
            </div>
          </template>

          <template #cell-enabled="{ value }">
            <span class="badge" :class="value ? 'badge-success' : 'badge-gray'">
              {{
                value
                  ? t("admin.cacheStrategies.enabled")
                  : t("admin.cacheStrategies.disabled")
              }}
            </span>
          </template>

          <template #cell-bound_group_count="{ value }">
            <span
              class="inline-flex items-center rounded bg-gray-100 px-2 py-0.5 text-xs font-medium text-gray-700 dark:bg-dark-600 dark:text-gray-300"
            >
              {{
                value
                  ? t("admin.cacheStrategies.groupCount", { count: value })
                  : t("admin.cacheStrategies.unbound")
              }}
            </span>
          </template>

          <template #cell-revision="{ value }">
            <span class="font-mono text-xs text-gray-500 dark:text-dark-400">
              v{{ value }}
            </span>
          </template>

          <template #cell-actions="{ row }">
            <div class="flex items-center gap-1">
              <button
                type="button"
                class="rounded-lg p-1.5 text-gray-500 transition-colors hover:bg-gray-100 hover:text-gray-700 dark:hover:bg-dark-600 dark:hover:text-gray-200"
                :title="t('common.edit')"
                @click="edit(row)"
              >
                <Icon name="edit" size="sm" />
                <span class="sr-only">
                  {{ t("common.edit") }}
                </span>
              </button>
              <button
                type="button"
                class="rounded-lg p-1.5 text-gray-500 transition-colors hover:bg-gray-100 hover:text-gray-700 dark:hover:bg-dark-600 dark:hover:text-gray-200"
                :title="t('admin.cacheStrategies.duplicate')"
                @click="duplicate(row)"
              >
                <Icon name="copy" size="sm" />
                <span class="sr-only">
                  {{ t("admin.cacheStrategies.duplicate") }}
                </span>
              </button>
              <button
                type="button"
                class="rounded-lg p-1.5 text-gray-500 transition-colors hover:bg-gray-100 hover:text-gray-700 dark:hover:bg-dark-600 dark:hover:text-gray-200"
                :title="
                  row.enabled
                    ? t('admin.cacheStrategies.disable')
                    : t('admin.cacheStrategies.enable')
                "
                @click="toggle(row)"
              >
                <Icon :name="row.enabled ? 'lock' : 'checkCircle'" size="sm" />
                <span class="sr-only">
                  {{
                    row.enabled
                      ? t("admin.cacheStrategies.disable")
                      : t("admin.cacheStrategies.enable")
                  }}
                </span>
              </button>
              <button
                type="button"
                class="rounded-lg p-1.5 text-gray-500 transition-colors hover:bg-red-50 hover:text-red-600 dark:hover:bg-red-900/20 dark:hover:text-red-400"
                :title="t('common.delete')"
                @click="requestRemove(row)"
              >
                <Icon name="trash" size="sm" />
                <span class="sr-only">
                  {{ t("common.delete") }}
                </span>
              </button>
            </div>
          </template>

          <template #empty>
            <EmptyState
              :title="t('admin.cacheStrategies.empty')"
              :description="t('admin.cacheStrategies.description')"
              :action-text="t('admin.cacheStrategies.create')"
              @action="openCreate"
            />
          </template>
        </DataTable>
      </template>
    </TablePageLayout>

    <BaseDialog
      :show="Boolean(editing)"
      :title="
        editing?.id
          ? t('admin.cacheStrategies.edit')
          : t('admin.cacheStrategies.create')
      "
      width="extra-wide"
      :close-on-escape="!saving"
      :show-close-button="!saving"
      @close="closeEditor"
    >
      <p v-if="error" role="alert" class="mb-4 text-sm text-red-600">{{ error }}</p>
      <form id="cache-strategy-form" @submit.prevent="save">
        <fieldset :disabled="saving || !bindingsReady" class="space-y-6">
        <section class="space-y-4">
          <div>
            <h3 class="text-sm font-semibold text-gray-900 dark:text-white">
              {{ t("admin.cacheStrategies.form.basic") }}
            </h3>
            <p class="mt-1 text-xs text-gray-500 dark:text-dark-400">
              {{ t("admin.cacheStrategies.form.basicHint") }}
            </p>
          </div>

          <div class="grid gap-4 md:grid-cols-2">
            <div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.name") }}
              </label>
              <input
                v-if="editing"
                v-model="editing.name"
                type="text"
                class="input"
                required
                :placeholder="t('admin.cacheStrategies.name')"
              />
            </div>

            <div v-if="editing">
              <label for="cache-strategy-platform" class="input-label">{{ t('admin.cacheStrategies.protocols.label') }}</label>
              <Select id="cache-strategy-platform" v-model="editing.config.protocol" :options="platformOptions" @update:model-value="handleProtocolChange">
                <template #selected="{ option }">
                  <span :class="['inline-flex items-center gap-1.5 rounded-full text-xs font-medium', platformBadgeLightClass(String(option?.value ?? ''))]">
                    <PlatformIcon :platform="String(option?.value ?? '')" size="xs" />
                    {{ platformLabel(String(option?.value ?? '')) }}
                  </span>
                </template>
                <template #option="{ option, selected }">
                  <span :class="['inline-flex min-w-0 items-center gap-1.5 rounded-full px-2 py-1 text-xs font-medium', platformBadgeLightClass(String(option.value))]">
                    <PlatformIcon :platform="String(option.value)" size="xs" />
                    <span class="truncate">{{ platformLabel(String(option.value)) }}</span>
                  </span>
                  <Icon v-if="selected" name="check" size="sm" class="flex-shrink-0 text-primary-500" />
                </template>
              </Select>
              <p class="mt-1 text-xs text-gray-500">{{ t('admin.cacheStrategies.protocols.hint') }}</p>
            </div>

            <div v-if="editing && !editing.id">
              <label class="input-label">
                {{ t("admin.cacheStrategies.templateLabel") }}
              </label>
              <Select
                v-model="selectedTemplateId"
                :options="templateOptions"
                :match-trigger-width="true"
                @update:model-value="applyTemplate"
              >
                <template #option="{ option, selected }">
                  <div class="min-w-0 flex-1">
                    <div class="truncate font-medium">
                      {{ option.label }}
                    </div>
                    <div
                      v-if="option.description"
                      class="mt-0.5 whitespace-normal break-words text-xs leading-4 text-gray-500 dark:text-dark-400"
                    >
                      {{ option.description }}
                    </div>
                  </div>
                  <Icon
                    v-if="selected"
                    name="check"
                    size="sm"
                    class="flex-shrink-0 text-primary-500"
                  />
                </template>
              </Select>
              <p class="mt-1 text-xs text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.templateHint") }}
              </p>
              <p
                v-if="selectedTemplateId !== 'blank'"
                class="mt-1 text-xs leading-5 text-gray-500 dark:text-dark-400"
              >
                {{ selectedTemplateDescription }}
              </p>
            </div>

            <div v-if="editing">
              <label class="input-label">
                {{ t("admin.cacheStrategies.kind") }}
              </label>
              <Select
                v-model="editing.config.kind"
                :options="kindOptions"
                @update:model-value="handleKindChange"
              />
              <p class="mt-1 text-xs text-gray-500 dark:text-dark-400">
                {{ kindDescription(editing.config.kind) }}
              </p>
            </div>

            <div v-if="editing" class="flex items-center justify-between gap-4">
              <div>
                <label class="input-label mb-0">
                  {{ t("admin.cacheStrategies.status") }}
                </label>
                <p class="mt-1 text-xs text-gray-500 dark:text-dark-400">
                  {{
                    editing.enabled
                      ? t("admin.cacheStrategies.enabled")
                      : t("admin.cacheStrategies.disabled")
                  }}
                </p>
              </div>
              <Toggle v-model="editing.enabled" />
            </div>

            <div class="md:col-span-2">
              <label class="input-label">
                {{ t("admin.cacheStrategies.descriptionLabel") }}
              </label>
              <textarea
                v-if="editing"
                v-model="editing.description"
                rows="2"
                class="input"
                :placeholder="t('admin.cacheStrategies.descriptionPlaceholder')"
              />
            </div>
          </div>
        </section>

        <CacheConfigModule v-if="editing" :title="t('admin.cacheStrategies.modules.title')" :hint="t('admin.cacheStrategies.modules.flowHint')">
          <p class="text-sm leading-7 text-primary-700 dark:text-primary-300">{{ t('admin.cacheStrategies.modules.flow') }}</p>
        </CacheConfigModule>
        <CacheUsageLimitsFields v-if="editing" v-model="editing.config" />
        <CacheCompensationFields v-if="editing && editing.config.kind !== 'disabled'" v-model="editing.config" />
        <UsageMultiplierFields v-if="editing?.config.kind === 'usage_multiplier'" v-model="editing.config" />
        <GeminiCacheStrategyFields v-if="editing?.config.protocol === 'gemini' && editing.config.kind !== 'usage_multiplier'" v-model="editing.config" />
        <template v-if="editing && cacheStrategyProtocol(editing.config) === 'anthropic' && editing.config.kind !== 'usage_multiplier'">
        <section v-if="editing" class="space-y-4 border-t border-gray-200 pt-5 dark:border-dark-700">
          <h3 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('admin.cacheStrategies.compatibility.title') }}</h3>
          <p class="text-xs text-gray-500 dark:text-dark-400">{{ t('admin.cacheStrategies.compatibility.hint') }}</p>
          <div class="grid gap-4 md:grid-cols-2">
            <div v-if="cacheStrategyProtocol(editing.config) === 'anthropic'">
              <label class="input-label">{{ t('admin.cacheStrategies.compatibility.ttl') }}</label>
              <Select :model-value="editing.config.reported_ttl_mode ?? ''" :options="reportedTtlModeOptions" @update:model-value="setReportedTtlMode" />
            </div>
            <div>
              <label class="input-label">{{ t('admin.cacheStrategies.compatibility.entryTtl') }}</label>
              <input v-model.number="editing.config.entry_ttl_seconds" type="number" min="0" max="2592000" class="input" />
            </div>
          </div>
          <button v-if="!editing.config.zero_usage_repair" type="button" class="btn btn-secondary" @click="initializeZeroUsageRepair">{{ t('admin.cacheStrategies.compatibility.configureRepair') }}</button>
          <div v-if="editing.config.zero_usage_repair" class="grid gap-4 md:grid-cols-2">
            <div v-for="side in zeroUsageSides" :key="side" class="space-y-3 rounded-lg border border-gray-200 p-3 dark:border-dark-700">
              <label class="flex items-center gap-2 text-sm">
                <input v-model="editing.config.zero_usage_repair[side].enabled" type="checkbox" class="checkbox" />
                {{ t(`admin.cacheStrategies.compatibility.${side}`) }}
              </label>
              <Select v-model="editing.config.zero_usage_repair[side].fallback" :options="zeroUsageFallbackOptions" />
              <div class="grid grid-cols-2 gap-3">
                <label class="input-label">{{ t('admin.cacheStrategies.compatibility.min') }}<input v-model.number="editing.config.zero_usage_repair[side].min_tokens" type="number" min="1" max="1000000" class="input mt-1" /></label>
                <label class="input-label">{{ t('admin.cacheStrategies.compatibility.max') }}<input v-model.number="editing.config.zero_usage_repair[side].max_tokens" type="number" min="1" max="1000000" class="input mt-1" /></label>
              </div>
              <label class="input-label">{{ t('admin.cacheStrategies.compatibility.ratio') }}<input v-model.number="editing.config.zero_usage_repair[side].ratio_percent" type="number" min="0.01" max="10000" step="0.01" class="input mt-1" /></label>
            </div>
          </div>
        </section>

        <section
          v-if="editing"
          class="space-y-4 border-t border-gray-200 pt-5 dark:border-dark-700"
        >
          <div class="flex items-start justify-between gap-4">
            <div>
              <h3 class="text-sm font-semibold text-gray-900 dark:text-white">
                {{ t("admin.cacheStrategies.form.usagePolicy") }}
              </h3>
              <p
                class="mt-1 max-w-3xl text-xs leading-5 text-gray-500 dark:text-dark-400"
              >
                {{ t("admin.cacheStrategies.form.usagePolicyHint") }}
              </p>
            </div>
            <Toggle v-model="editing.config.usage.enabled" />
          </div>

          <div
            v-if="editing.config.usage.enabled"
            class="rounded-lg bg-primary-50/60 px-4 py-3 text-xs leading-5 text-primary-800 dark:bg-primary-950/20 dark:text-primary-200"
          >
            {{ t("admin.cacheStrategies.form.usageFlow") }}
            <div class="mt-2">
              {{ t("admin.cacheStrategies.form.usageExample") }}
            </div>
          </div>

          <CacheShapingFields v-model="editing.config" />

          <div v-if="editing.config.usage.enabled">
            <label class="flex items-center gap-2 text-sm">
              <input
                v-model="editing.config.usage.skip_non_stream_usage_projection"
                type="checkbox"
                class="checkbox"
              />
              <span>
                {{
                  t("admin.cacheStrategies.form.skipNonStreamUsageProjection")
                }}
              </span>
            </label>
            <p class="mt-1 text-xs leading-5 text-gray-500 dark:text-dark-400">
              {{
                t("admin.cacheStrategies.form.skipNonStreamUsageProjectionHint")
              }}
            </p>
          </div>

          <details v-if="editing.config.usage.enabled" class="space-y-4">
            <summary class="cursor-pointer text-sm font-semibold">{{ t('admin.cacheStrategies.form.usagePolicy') }} · {{ t('admin.cacheStrategies.advanced.title') }}</summary>
          <div class="grid gap-4 xl:grid-cols-2">
            <div
              class="space-y-3 rounded-lg bg-gray-50/60 p-4 dark:bg-dark-800/40"
            >
              <div>
                <h4 class="text-sm font-medium text-gray-900 dark:text-white">
                  {{ t("admin.cacheStrategies.form.usageInput") }}
                </h4>
                <p
                  class="mt-1 text-xs leading-5 text-gray-500 dark:text-dark-400"
                >
                  {{ t("admin.cacheStrategies.form.usageInputHint") }}
                </p>
              </div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.usageMode") }}
              </label>
              <Select
                v-model="editing.config.usage.input.mode"
                :options="usageModeOptions"
              />
              <div
                v-if="editing.config.usage.input.mode === 'sample_max'"
                class="grid gap-3 sm:grid-cols-2"
              >
                <div>
                  <label class="input-label">
                    {{ t("admin.cacheStrategies.form.usageMaxTokens") }}
                  </label>
                  <input
                    v-model.number="editing.config.usage.input.max_tokens"
                    type="number"
                    class="input"
                    min="1"
                  />
                </div>
              </div>
              <div
                v-if="editing.config.usage.input.mode === 'sample_target'"
                class="grid gap-3 sm:grid-cols-2"
              >
                <div>
                  <label class="input-label">
                    {{ t("admin.cacheStrategies.form.usageTargetTokens") }}
                  </label>
                  <input
                    v-model.number="editing.config.usage.input.target_tokens"
                    type="number"
                    class="input"
                    min="1"
                  />
                </div>
                <div>
                  <label class="input-label">
                    {{
                      t("admin.cacheStrategies.form.usageNormalMaxMultiplier")
                    }}
                  </label>
                  <input
                    v-model.number="
                      editing.config.usage.input.normal_max_multiplier
                    "
                    type="number"
                    class="input"
                    min="1"
                    step="0.01"
                  />
                </div>
              </div>
              <label
                class="flex items-center justify-between gap-3 rounded-lg bg-white/80 px-3 py-2.5 dark:bg-dark-900/40"
              >
                <span class="text-sm text-gray-700 dark:text-gray-200">
                  {{ t("admin.cacheStrategies.form.moveInputDelta") }}
                </span>
                <Toggle
                  v-model="editing.config.usage.input.move_delta_to_cache_read"
                />
              </label>
            </div>

            <div
              class="space-y-3 rounded-lg bg-gray-50/60 p-4 dark:bg-dark-800/40"
            >
              <div>
                <h4 class="text-sm font-medium text-gray-900 dark:text-white">
                  {{ t("admin.cacheStrategies.form.usageOutput") }}
                </h4>
                <p
                  class="mt-1 text-xs leading-5 text-gray-500 dark:text-dark-400"
                >
                  {{ t("admin.cacheStrategies.form.usageOutputHint") }}
                </p>
              </div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.usageMode") }}
              </label>
              <Select
                v-model="editing.config.usage.output.mode"
                :options="usageModeOptions"
              />
              <div
                v-if="editing.config.usage.output.mode === 'sample_max'"
                class="grid gap-3 sm:grid-cols-2"
              >
                <div>
                  <label class="input-label">
                    {{ t("admin.cacheStrategies.form.usageMaxTokens") }}
                  </label>
                  <input
                    v-model.number="editing.config.usage.output.max_tokens"
                    type="number"
                    class="input"
                    min="1"
                  />
                </div>
              </div>
              <div
                v-if="editing.config.usage.output.mode === 'sample_target'"
                class="grid gap-3 sm:grid-cols-2"
              >
                <div>
                  <label class="input-label">
                    {{ t("admin.cacheStrategies.form.usageTargetTokens") }}
                  </label>
                  <input
                    v-model.number="editing.config.usage.output.target_tokens"
                    type="number"
                    class="input"
                    min="1"
                  />
                </div>
                <div>
                  <label class="input-label">
                    {{
                      t("admin.cacheStrategies.form.usageNormalMaxMultiplier")
                    }}
                  </label>
                  <input
                    v-model.number="
                      editing.config.usage.output.normal_max_multiplier
                    "
                    type="number"
                    class="input"
                    min="1"
                    step="0.01"
                  />
                </div>
              </div>
              <label class="flex items-center gap-2 text-sm">
                <input
                  v-model="editing.config.usage.output_uplift_enabled"
                  type="checkbox"
                  class="checkbox"
                />
                <span>
                  {{ t("admin.cacheStrategies.form.outputUpliftEnabled") }}
                </span>
              </label>
              <p class="text-xs leading-5 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.outputUpliftEnabledHint") }}
              </p>
              <div class="grid gap-3 sm:grid-cols-2">
                <div>
                  <label class="input-label">
                    {{ t("admin.cacheStrategies.form.outputUpliftMinTokens") }}
                  </label>
                  <input
                    v-model.number="
                      editing.config.usage.output_uplift_min_tokens
                    "
                    type="number"
                    class="input"
                    min="0"
                    :disabled="!editing.config.usage.output_uplift_enabled"
                  />
                </div>
                <div>
                  <label class="input-label">
                    {{ t("admin.cacheStrategies.form.outputUpliftPercent") }}
                  </label>
                  <input
                    v-model.number="editing.config.usage.output_uplift_percent"
                    type="number"
                    class="input"
                    min="0"
                    max="200"
                    :disabled="!editing.config.usage.output_uplift_enabled"
                  />
                </div>
              </div>
              <label class="flex items-center gap-2 text-sm">
                <input
                  v-model="editing.config.usage.final_output_guard_enabled"
                  type="checkbox"
                  class="checkbox"
                />
                <span>
                  {{ t("admin.cacheStrategies.form.finalOutputGuardEnabled") }}
                </span>
              </label>
              <p class="text-xs leading-5 text-gray-500 dark:text-dark-400">
                {{
                  t("admin.cacheStrategies.form.finalOutputGuardEnabledHint")
                }}
              </p>
              <div>
                <label class="input-label">
                  {{ t("admin.cacheStrategies.form.finalOutputMaxTokens") }}
                </label>
                <input
                  v-model.number="editing.config.usage.final_output_max_tokens"
                  type="number"
                  class="input"
                  min="0"
                />
              </div>
              <div class="grid gap-3 sm:grid-cols-2">
                <div>
                  <label class="input-label">
                    {{
                      t("admin.cacheStrategies.form.finalOutputJitterMinTokens")
                    }}
                  </label>
                  <input
                    v-model.number="
                      editing.config.usage.final_output_jitter_min_tokens
                    "
                    type="number"
                    class="input"
                    min="0"
                  />
                </div>
                <div>
                  <label class="input-label">
                    {{
                      t("admin.cacheStrategies.form.finalOutputJitterMaxTokens")
                    }}
                  </label>
                  <input
                    v-model.number="
                      editing.config.usage.final_output_jitter_max_tokens
                    "
                    type="number"
                    class="input"
                    min="0"
                  />
                </div>
              </div>
              <p class="text-xs leading-5 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.finalCapJitterHint") }}
              </p>
              <p class="text-xs leading-5 text-amber-600 dark:text-amber-400">
                {{
                  t(
                    "admin.cacheStrategies.form.finalCapJitterValidationHint",
                  )
                }}
              </p>
            </div>

            <div
              class="space-y-3 rounded-lg bg-gray-50/60 p-4 dark:bg-dark-800/40"
            >
              <div>
                <h4 class="text-sm font-medium text-gray-900 dark:text-white">
                  {{ t("admin.cacheStrategies.form.usageCacheRead") }}
                </h4>
                <p
                  class="mt-1 text-xs leading-5 text-gray-500 dark:text-dark-400"
                >
                  {{ t("admin.cacheStrategies.form.usageCacheReadHint") }}
                </p>
              </div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.usageMode") }}
              </label>
              <Select
                v-model="editing.config.usage.cache_read.mode"
                :options="usageModeOptions"
              />
              <div
                v-if="editing.config.usage.cache_read.mode === 'sample_max'"
                class="grid gap-3 sm:grid-cols-2"
              >
                <div>
                  <label class="input-label">
                    {{ t("admin.cacheStrategies.form.usageMaxTokens") }}
                  </label>
                  <input
                    v-model.number="editing.config.usage.cache_read.max_tokens"
                    type="number"
                    class="input"
                    min="1"
                  />
                </div>
              </div>
              <div
                v-if="editing.config.usage.cache_read.mode === 'sample_target'"
                class="grid gap-3 sm:grid-cols-2"
              >
                <div>
                  <label class="input-label">
                    {{ t("admin.cacheStrategies.form.usageTargetTokens") }}
                  </label>
                  <input
                    v-model.number="
                      editing.config.usage.cache_read.target_tokens
                    "
                    type="number"
                    class="input"
                    min="1"
                  />
                </div>
                <div>
                  <label class="input-label">
                    {{
                      t("admin.cacheStrategies.form.usageNormalMaxMultiplier")
                    }}
                  </label>
                  <input
                    v-model.number="
                      editing.config.usage.cache_read.normal_max_multiplier
                    "
                    type="number"
                    class="input"
                    min="1"
                    step="0.01"
                  />
                </div>
              </div>
              <div>
                <label class="input-label">
                  {{ t("admin.cacheStrategies.form.finalCacheReadMaxTokens") }}
                </label>
                <input
                  v-model.number="
                    editing.config.usage.final_cache_read_max_tokens
                  "
                  type="number"
                  class="input"
                  min="0"
                />
              </div>
              <div class="grid gap-3 sm:grid-cols-2">
                <div>
                  <label class="input-label">
                    {{
                      t(
                        "admin.cacheStrategies.form.finalCacheReadJitterMinTokens",
                      )
                    }}
                  </label>
                  <input
                    v-model.number="
                      editing.config.usage.final_cache_read_jitter_min_tokens
                    "
                    type="number"
                    class="input"
                    min="0"
                  />
                </div>
                <div>
                  <label class="input-label">
                    {{
                      t(
                        "admin.cacheStrategies.form.finalCacheReadJitterMaxTokens",
                      )
                    }}
                  </label>
                  <input
                    v-model.number="
                      editing.config.usage.final_cache_read_jitter_max_tokens
                    "
                    type="number"
                    class="input"
                    min="0"
                  />
                </div>
              </div>
              <p class="text-xs leading-5 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.finalCapJitterHint") }}
              </p>
              <p class="text-xs leading-5 text-amber-600 dark:text-amber-400">
                {{
                  t(
                    "admin.cacheStrategies.form.finalCapJitterValidationHint",
                  )
                }}
              </p>
            </div>

            <div
              class="space-y-3 rounded-lg bg-gray-50/60 p-4 dark:bg-dark-800/40"
            >
              <div>
                <h4 class="text-sm font-medium text-gray-900 dark:text-white">
                  {{ t("admin.cacheStrategies.form.usageCacheCreation") }}
                </h4>
                <p
                  class="mt-1 text-xs leading-5 text-gray-500 dark:text-dark-400"
                >
                  {{ t("admin.cacheStrategies.form.usageCacheCreationHint") }}
                </p>
              </div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.usageMode") }}
              </label>
              <Select
                v-model="editing.config.usage.cache_creation.mode"
                :options="usageModeOptions"
              />
              <div
                v-if="editing.config.usage.cache_creation.mode === 'sample_max'"
                class="grid gap-3 sm:grid-cols-2"
              >
                <div>
                  <label class="input-label">
                    {{ t("admin.cacheStrategies.form.usageMaxTokens") }}
                  </label>
                  <input
                    v-model.number="
                      editing.config.usage.cache_creation.max_tokens
                    "
                    type="number"
                    class="input"
                    min="1"
                  />
                </div>
              </div>
              <div
                v-if="
                  editing.config.usage.cache_creation.mode === 'sample_target'
                "
                class="grid gap-3 sm:grid-cols-2"
              >
                <div>
                  <label class="input-label">
                    {{ t("admin.cacheStrategies.form.usageTargetTokens") }}
                  </label>
                  <input
                    v-model.number="
                      editing.config.usage.cache_creation.target_tokens
                    "
                    type="number"
                    class="input"
                    min="1"
                  />
                </div>
                <div>
                  <label class="input-label">
                    {{
                      t("admin.cacheStrategies.form.usageNormalMaxMultiplier")
                    }}
                  </label>
                  <input
                    v-model.number="
                      editing.config.usage.cache_creation.normal_max_multiplier
                    "
                    type="number"
                    class="input"
                    min="1"
                    step="0.01"
                  />
                </div>
              </div>
              <div>
                <label class="input-label">
                  {{
                    t("admin.cacheStrategies.form.finalCacheCreationMaxTokens")
                  }}
                </label>
                <input
                  v-model.number="
                    editing.config.usage.final_cache_creation_max_tokens
                  "
                  type="number"
                  class="input"
                  min="0"
                />
              </div>
              <div class="grid gap-3 sm:grid-cols-2">
                <div>
                  <label class="input-label">
                    {{
                      t(
                        "admin.cacheStrategies.form.finalCacheCreationJitterMinTokens",
                      )
                    }}
                  </label>
                  <input
                    v-model.number="
                      editing.config.usage
                        .final_cache_creation_jitter_min_tokens
                    "
                    type="number"
                    class="input"
                    min="0"
                  />
                </div>
                <div>
                  <label class="input-label">
                    {{
                      t(
                        "admin.cacheStrategies.form.finalCacheCreationJitterMaxTokens",
                      )
                    }}
                  </label>
                  <input
                    v-model.number="
                      editing.config.usage
                        .final_cache_creation_jitter_max_tokens
                    "
                    type="number"
                    class="input"
                    min="0"
                  />
                </div>
              </div>
              <p class="text-xs leading-5 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.finalCapJitterHint") }}
              </p>
              <p class="text-xs leading-5 text-amber-600 dark:text-amber-400">
                {{
                  t(
                    "admin.cacheStrategies.form.finalCapJitterValidationHint",
                  )
                }}
              </p>
            </div>
          </div>
          </details>
        </section>

        <section
          v-if="editing"
          class="space-y-4 border-t border-gray-200 pt-5 dark:border-dark-700"
        >
          <div>
            <h3 class="text-sm font-semibold text-gray-900 dark:text-white">
              {{ t("admin.cacheStrategies.form.behavior") }}
            </h3>
            <p class="mt-1 text-xs text-gray-500 dark:text-dark-400">
              {{ t("admin.cacheStrategies.form.behaviorHint") }}
            </p>
          </div>

          <div class="grid gap-4 md:grid-cols-2 lg:grid-cols-3">
            <div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.coverageRatio") }}
              </label>
              <input
                v-model.number="editing.config.coverage_ratio"
                type="number"
                class="input"
                min="0"
                max="1"
                step="0.01"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.coverageRatioHint") }}
              </p>
            </div>
            <div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.usageRatio") }}
              </label>
              <input
                v-model.number="editing.config.usage_ratio"
                type="number"
                class="input"
                min="0"
                max="1"
                step="0.01"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.usageRatioHint") }}
              </p>
            </div>
            <div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.ratioMode") }}
              </label>
              <Select
                v-model="editing.config.ratio_mode"
                :options="ratioModeOptions"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.ratioModeHint") }}
              </p>
            </div>
            <div v-if="editing.config.ratio_mode === 'independent'">
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.readRatio") }}
              </label>
              <input
                v-model.number="editing.config.read_ratio"
                type="number"
                class="input"
                min="0"
                max="1"
                step="0.01"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.readRatioHint") }}
              </p>
            </div>
            <div v-if="editing.config.ratio_mode === 'independent'">
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.creationRatio") }}
              </label>
              <input
                v-model.number="editing.config.creation_ratio"
                type="number"
                class="input"
                min="0"
                max="1"
                step="0.01"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.creationRatioHint") }}
              </p>
            </div>
            <div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.breakpointMode") }}
              </label>
              <Select
                v-model="editing.config.breakpoint_mode"
                :options="breakpointOptions"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.breakpointModeHint") }}
              </p>
            </div>
            <div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.scopeMode") }}
              </label>
              <Select
                v-model="editing.config.scope_mode"
                :options="scopeModeOptions"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.scopeModeHint") }}
              </p>
            </div>
            <div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.dynamicContentMode") }}
              </label>
              <Select
                v-model="editing.config.dynamic_content_mode"
                :options="dynamicContentModeOptions"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.dynamicContentModeHint") }}
              </p>
            </div>
            <div>
              <label
                class="flex items-center justify-between gap-3 rounded-lg bg-gray-50/60 px-3 py-2.5 dark:bg-dark-800/40"
              >
                <span class="text-sm text-gray-700 dark:text-gray-200">
                  {{ t("admin.cacheStrategies.form.allowDerivedSession") }}
                </span>
                <Toggle v-model="editing.config.allow_derived_session" />
              </label>
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.allowDerivedSessionHint") }}
              </p>
            </div>
          </div>
        </section>

        <details
          v-if="editing"
          class="space-y-4 border-t border-gray-200 pt-5 dark:border-dark-700"
        >
          <summary class="cursor-pointer text-sm font-semibold">{{ t("admin.cacheStrategies.form.limits") }}</summary>
          <div>
            <h3 class="text-sm font-semibold text-gray-900 dark:text-white">
              {{ t("admin.cacheStrategies.form.limits") }}
            </h3>
            <p class="mt-1 text-xs text-gray-500 dark:text-dark-400">
              {{ t("admin.cacheStrategies.form.limitsHint") }}
            </p>
          </div>

          <CacheConfigModule :title="t('admin.cacheStrategies.modules.candidate')" :hint="t('admin.cacheStrategies.modules.candidateHint')">
            <div class="grid gap-4 md:grid-cols-2">
<div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.minCacheableTokens") }}
              </label>
              <input
                v-model.number="editing.config.min_cacheable_tokens"
                type="number"
                class="input"
                min="0"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.minCacheableTokensHint") }}
              </p>
            </div>
<div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.maxCoverageTokens") }}
              </label>
              <input
                v-model.number="editing.config.max_coverage_tokens"
                type="number"
                class="input"
                min="0"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.maxCoverageTokensHint") }}
              </p>
            </div>
<div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.maxCreationTokens") }}
              </label>
              <input
                v-model.number="
                  editing.config.max_new_creation_tokens_per_request
                "
                type="number"
                class="input"
                min="0"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.maxCreationTokensHint") }}
              </p>
            </div>
            </div>
          </CacheConfigModule>
          <CacheConfigModule :title="t('admin.cacheStrategies.modules.lifetime')" :hint="t('admin.cacheStrategies.modules.stateHint')">
            <div class="grid gap-4 md:grid-cols-2">
<div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.defaultTtlSeconds") }}
              </label>
              <input
                v-model.number="editing.config.default_ttl_seconds"
                type="number"
                class="input"
                min="1"
                max="3600"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.defaultTtlSecondsHint") }}
              </p>
            </div>
<div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.hourTtlSeconds") }}
              </label>
              <input
                v-model.number="editing.config.hour_ttl_seconds"
                type="number"
                class="input"
                min="1"
                max="3600"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.hourTtlSecondsHint") }}
              </p>
            </div>
<div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.forcedTtlTier") }}
              </label>
              <Select
                v-model="editing.config.forced_ttl_tier"
                :options="forcedTtlTierOptions"
                :disabled="!!editing.config.reported_ttl_mode"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.forcedTtlTierHint") }}
              </p>
            </div>
<div>
              <label class="flex items-center gap-2 text-sm">
                <input
                  v-model="editing.config.trust_upstream_ttl_tier"
                  :disabled="!!editing.config.reported_ttl_mode"
                  type="checkbox"
                  class="checkbox"
                />
                <span>
                  {{ t("admin.cacheStrategies.form.trustUpstreamTtlTier") }}
                </span>
              </label>
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.trustUpstreamTtlTierHint") }}
              </p>
            </div>
            </div>
          </CacheConfigModule>
          <CacheConfigModule :title="t('admin.cacheStrategies.modules.scale')" :hint="t('admin.cacheStrategies.modules.candidateHint')">
            <div class="grid gap-4 md:grid-cols-2">
<div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.tokenScale") }}
              </label>
              <input
                v-model.number="editing.config.token_scale"
                type="number"
                class="input"
                min="1"
                max="3"
                step="0.01"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.tokenScaleHint") }}
              </p>
            </div>
<div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.scaleMinInputTokens") }}
              </label>
              <input
                v-model.number="editing.config.scale_min_input_tokens"
                type="number"
                class="input"
                min="0"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.scaleMinInputTokensHint") }}
              </p>
            </div>
<div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.maxSimulatedInputTokens") }}
              </label>
              <input
                v-model.number="editing.config.max_simulated_input_tokens"
                type="number"
                class="input"
                min="0"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.maxSimulatedInputTokensHint") }}
              </p>
            </div>
<div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.capJitterMinTokens") }}
              </label>
              <input
                v-model.number="editing.config.cap_jitter_min_tokens"
                type="number"
                class="input"
                min="0"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.capJitterMinTokensHint") }}
              </p>
            </div>
<div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.capJitterMaxTokens") }}
              </label>
              <input
                v-model.number="editing.config.cap_jitter_max_tokens"
                type="number"
                class="input"
                min="0"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.capJitterMaxTokensHint") }}
              </p>
            </div>
            </div>
          </CacheConfigModule>
          <CacheConfigModule :title="t('admin.cacheStrategies.modules.state')" :hint="t('admin.cacheStrategies.modules.stateHint')">
            <div class="grid gap-4 md:grid-cols-2">
<div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.maxEntriesPerScope") }}
              </label>
              <input
                v-model.number="editing.config.max_entries_per_scope"
                type="number"
                class="input"
                min="0"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.maxEntriesPerScopeHint") }}
              </p>
            </div>
<div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.maxEntriesGlobal") }}
              </label>
              <input
                v-model.number="editing.config.max_entries_global"
                type="number"
                class="input"
                min="0"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.maxEntriesGlobalHint") }}
              </p>
            </div>
<div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.estimatedBytesLimit") }}
              </label>
              <input
                v-model.number="editing.config.estimated_bytes_limit"
                type="number"
                class="input"
                min="0"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.estimatedBytesLimitHint") }}
              </p>
            </div>
<div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.expireAfterIdleSeconds") }}
              </label>
              <input
                v-model.number="editing.config.expire_after_idle_seconds"
                type="number"
                class="input"
                min="0"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.expireAfterIdleSecondsHint") }}
              </p>
            </div>
            </div>
          </CacheConfigModule>
        </details>

        <section
          v-if="editing"
          class="space-y-4 border-t border-gray-200 pt-5 dark:border-dark-700"
        >
          <div>
            <h3 class="text-sm font-semibold text-gray-900 dark:text-white">
              {{ t("admin.cacheStrategies.form.segments") }}
            </h3>
            <p class="mt-1 text-xs text-gray-500 dark:text-dark-400">
              {{ t("admin.cacheStrategies.form.segmentsHint") }}
            </p>
          </div>

          <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
            <div>
              <label
                class="flex items-center justify-between gap-3 rounded-lg bg-gray-50/60 px-3 py-2.5 dark:bg-dark-800/40"
              >
                <span class="text-sm text-gray-700 dark:text-gray-200">
                  {{ t("admin.cacheStrategies.form.cacheSystem") }}
                </span>
                <Toggle v-model="editing.config.cache_system" />
              </label>
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.cacheSystemHint") }}
              </p>
            </div>
            <div>
              <label
                class="flex items-center justify-between gap-3 rounded-lg bg-gray-50/60 px-3 py-2.5 dark:bg-dark-800/40"
              >
                <span class="text-sm text-gray-700 dark:text-gray-200">
                  {{ t("admin.cacheStrategies.form.cacheTools") }}
                </span>
                <Toggle v-model="editing.config.cache_tools" />
              </label>
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.cacheToolsHint") }}
              </p>
            </div>
            <div>
              <label
                class="flex items-center justify-between gap-3 rounded-lg bg-gray-50/60 px-3 py-2.5 dark:bg-dark-800/40"
              >
                <span class="text-sm text-gray-700 dark:text-gray-200">
                  {{ t("admin.cacheStrategies.form.cacheHistory") }}
                </span>
                <Toggle v-model="editing.config.cache_history" />
              </label>
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.cacheHistoryHint") }}
              </p>
            </div>
            <div>
              <label
                class="flex items-center justify-between gap-3 rounded-lg bg-gray-50/60 px-3 py-2.5 dark:bg-dark-800/40"
              >
                <span class="text-sm text-gray-700 dark:text-gray-200">
                  {{ t("admin.cacheStrategies.form.cacheToolResults") }}
                </span>
                <Toggle v-model="editing.config.cache_tool_results" />
              </label>
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.cacheToolResultsHint") }}
              </p>
            </div>
            <div>
              <label
                class="flex items-center justify-between gap-3 rounded-lg bg-gray-50/60 px-3 py-2.5 dark:bg-dark-800/40"
              >
                <span class="text-sm text-gray-700 dark:text-gray-200">
                  {{ t("admin.cacheStrategies.form.currentUserStablePrefix") }}
                </span>
                <Toggle
                  v-model="editing.config.cache_current_user_stable_prefix"
                />
              </label>
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.currentUserStablePrefixHint") }}
              </p>
            </div>
            <div>
              <label
                class="flex items-center justify-between gap-3 rounded-lg bg-gray-50/60 px-3 py-2.5 dark:bg-dark-800/40"
              >
                <span class="text-sm text-gray-700 dark:text-gray-200">
                  {{ t("admin.cacheStrategies.form.incrementalCreation") }}
                </span>
                <Toggle v-model="editing.config.incremental_create_enabled" />
              </label>
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{ t("admin.cacheStrategies.form.incrementalCreationHint") }}
              </p>
            </div>
          </div>

          <div
            v-if="editing.config.cache_current_user_stable_prefix"
            class="max-w-sm"
          >
            <label class="input-label">
              {{
                t("admin.cacheStrategies.form.currentUserStablePrefixMaxTokens")
              }}
            </label>
            <input
              v-model.number="
                editing.config.current_user_stable_prefix_max_tokens
              "
              type="number"
              class="input"
              min="0"
            />
            <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
              {{
                t(
                  "admin.cacheStrategies.form.currentUserStablePrefixMaxTokensHint",
                )
              }}
            </p>
          </div>
        </section>

        <details
          v-if="editing"
          class="space-y-4 border-t border-gray-200 pt-5 dark:border-dark-700"
        >
          <summary class="cursor-pointer text-sm font-semibold">{{ t("admin.cacheStrategies.form.creationControl") }}</summary>
          <div>
            <h3 class="text-sm font-semibold text-gray-900 dark:text-white">
              {{ t("admin.cacheStrategies.form.creationControl") }}
            </h3>
            <p class="mt-1 text-xs text-gray-500 dark:text-dark-400">
              {{ t("admin.cacheStrategies.form.creationControlHint") }}
            </p>
          </div>

          <div
            class="flex items-center justify-between gap-4 rounded-lg bg-gray-50/60 px-3 py-2.5 dark:bg-dark-800/40"
          >
            <span class="text-sm text-gray-700 dark:text-gray-200">
              {{ t("admin.cacheStrategies.form.creationControlEnabled") }}
            </span>
            <Toggle v-model="editing.config.creation_control.enabled" />
          </div>
          <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
            {{ t("admin.cacheStrategies.form.creationControlEnabledHint") }}
          </p>

          <div v-if="editing.config.creation_control.enabled" class="space-y-5">
            <div class="grid gap-4 md:grid-cols-2">
              <div>
                <label class="input-label">{{ t("admin.cacheStrategies.form.creationControlScopeMode") }}</label>
                <Select
                  v-model="editing.config.creation_control.scope_mode"
                  :options="[
                    { value: 'conversation_model', label: t('admin.cacheStrategies.form.creationControlConversationModel') },
                    { value: 'credential_conversation_model', label: t('admin.cacheStrategies.form.creationControlCredentialConversationModel') },
                  ]"
                />
                <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">{{ t("admin.cacheStrategies.form.creationControlScopeModeHint") }}</p>
              </div>
              <div>
                <label class="input-label">{{ t("admin.cacheStrategies.form.creationControlExpireAfterIdleSeconds") }}</label>
                <input v-model.number="editing.config.creation_control.expire_after_idle_seconds" type="number" class="input" min="0" max="2592000" />
                <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">{{ t("admin.cacheStrategies.form.creationControlExpireAfterIdleSecondsHint") }}</p>
              </div>
            </div>
            <CacheConfigModule :title="t('admin.cacheStrategies.modules.creation')" :hint="t('admin.cacheStrategies.modules.creationHint')"><div class="grid gap-4 md:grid-cols-2"><div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.minCreationDeltaTokens") }}
              </label>
              <input
                v-model.number="
                  editing.config.creation_control.min_creation_delta_tokens
                "
                type="number"
                class="input"
                min="0"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{
                  t(
                    "admin.cacheStrategies.form.minCreationDeltaTokensHint",
                  )
                }}
              </p>
            </div>
<div>
              <label class="input-label">
                {{
                  t("admin.cacheStrategies.form.minSuccessfulRequestsBetween")
                }}
              </label>
              <input
                v-model.number="
                  editing.config.creation_control
                    .min_successful_requests_between
                "
                type="number"
                class="input"
                min="0"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{
                  t(
                    "admin.cacheStrategies.form.minSuccessfulRequestsBetweenHint",
                  )
                }}
              </p>
            </div>
<div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.minCreationIntervalSeconds") }}
              </label>
              <input
                v-model.number="
                  editing.config.creation_control.min_creation_interval_seconds
                "
                type="number"
                class="input"
                min="0"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{
                  t(
                    "admin.cacheStrategies.form.minCreationIntervalSecondsHint",
                  )
                }}
              </p>
            </div></div></CacheConfigModule>
            <CacheConfigModule :title="t('admin.cacheStrategies.modules.candidate')" :hint="t('admin.cacheStrategies.modules.writeHint')"><div class="grid gap-4 md:grid-cols-2"><div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.maxCreationTokensPerEvent") }}
              </label>
              <input
                v-model.number="
                  editing.config.creation_control.max_creation_tokens_per_event
                "
                type="number"
                class="input"
                min="0"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{
                  t(
                    "admin.cacheStrategies.form.maxCreationTokensPerEventHint",
                  )
                }}
              </p>
            </div></div></CacheConfigModule>
            <CacheConfigModule :title="t('admin.cacheStrategies.modules.state')" :hint="t('admin.cacheStrategies.modules.creationHint')"><div class="grid gap-4 md:grid-cols-2"><div>
              <label class="input-label">
                {{
                  t("admin.cacheStrategies.form.creationBudgetWindowSeconds")
                }}
              </label>
              <input
                v-model.number="
                  editing.config.creation_control.creation_budget_window_seconds
                "
                type="number"
                class="input"
                min="0"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{
                  t(
                    "admin.cacheStrategies.form.creationBudgetWindowSecondsHint",
                  )
                }}
              </p>
            </div>
<div>
              <label class="input-label">
                {{ t("admin.cacheStrategies.form.maxCreationTokensPerWindow") }}
              </label>
              <input
                v-model.number="
                  editing.config.creation_control.max_creation_tokens_per_window
                "
                type="number"
                class="input"
                min="0"
              />
              <p class="mt-1 text-xs leading-4 text-gray-500 dark:text-dark-400">
                {{
                  t(
                    "admin.cacheStrategies.form.maxCreationTokensPerWindowHint",
                  )
                }}
              </p>
            </div></div></CacheConfigModule>
          </div>
        </details>

        </template>

        <section
          v-if="editing"
          class="space-y-4 border-t border-gray-200 pt-5 dark:border-dark-700"
        >
          <div>
            <h3 class="text-sm font-semibold text-gray-900 dark:text-white">
              {{ t("admin.cacheStrategies.form.bindings") }}
            </h3>
            <p class="mt-1 text-xs text-gray-500 dark:text-dark-400">
              {{ t("admin.cacheStrategies.form.bindingsHint") }}
            </p>
            <p class="mt-1 text-xs leading-5 text-gray-500 dark:text-dark-400">
              {{ t("admin.cacheStrategies.form.cacheNamespaceHint") }}
            </p>
          </div>

          <GroupSelector
            v-model="selectedGroupIds"
            :groups="compatibleGroups"
            :label="t('admin.cacheStrategies.boundGroups')"
            :disabled-group-ids="disabledGroupIds"
            searchable="auto"
          />
        </section>
        </fieldset>
      </form>

      <template #footer>
        <div class="flex justify-end gap-2">
          <button type="button" class="btn btn-secondary" :disabled="saving" @click="closeEditor">
            {{ t("common.cancel") }}
          </button>
          <button
            type="submit"
            form="cache-strategy-form"
            class="btn btn-primary"
            :disabled="saving || !bindingsReady"
          >
            {{ saving ? t("common.saving") : t("common.save") }}
          </button>
        </div>
      </template>
    </BaseDialog>

    <ConfirmDialog
      :show="showDeleteConfirm"
      :title="t('admin.cacheStrategies.delete')"
      :message="
        t('admin.cacheStrategies.deleteConfirm', {
          name: deleting?.name,
        })
      "
      :confirm-text="t('common.delete')"
      :cancel-text="t('common.cancel')"
      :danger="true"
      @confirm="confirmRemove"
      @cancel="showDeleteConfirm = false"
    />
  </AppLayout>
</template>

<script setup lang="ts">
import { useDebounceFn } from "@vueuse/core";
import { computed, onMounted, reactive, ref, watch } from "vue";
import { useI18n } from "vue-i18n";

import BaseDialog from "@/components/common/BaseDialog.vue";
import ConfirmDialog from "@/components/common/ConfirmDialog.vue";
import DataTable from "@/components/common/DataTable.vue";
import EmptyState from "@/components/common/EmptyState.vue";
import GroupSelector from "@/components/common/GroupSelector.vue";
import PlatformIcon from "@/components/common/PlatformIcon.vue";
import Select from "@/components/common/Select.vue";
import Toggle from "@/components/common/Toggle.vue";
import type { Column } from "@/components/common/types";
import Icon from "@/components/icons/Icon.vue";
import AppLayout from "@/components/layout/AppLayout.vue";
import TablePageLayout from "@/components/layout/TablePageLayout.vue";
import api, {
  type CacheStrategy,
  type CacheStrategyConfig,
} from "@/api/admin/cacheStrategies";
import GeminiCacheStrategyFields from "@/components/admin/GeminiCacheStrategyFields.vue";
import { createCacheStrategyDrafts, completeCacheStrategyConfig } from "./cacheStrategyEditor";
import UsageMultiplierFields from "@/components/admin/UsageMultiplierFields.vue";
import CacheCompensationFields from "@/components/admin/CacheCompensationFields.vue";
import CacheUsageLimitsFields from "@/components/admin/CacheUsageLimitsFields.vue";
import { cacheStrategyProtocol, configureCacheProtocol, filterCacheStrategyPlatforms, geminiCacheKinds } from "./cacheStrategyProtocols";
import CacheConfigModule from "@/components/admin/CacheConfigModule.vue";
import CacheShapingFields from "@/components/admin/CacheShapingFields.vue";
import groupsAPI from "@/api/admin/groups";
import { useAppStore } from "@/stores/app";
import type { AdminGroup } from "@/types";
import { CONCRETE_PLATFORM_OPTIONS } from "@/constants/platforms";
import { extractI18nErrorMessage } from "@/utils/apiError";
import { platformBadgeLightClass, platformLabel } from "@/utils/platformColors";
import {
  cacheStrategyTemplates,
  createDefaultCacheStrategyConfig,
  type CacheStrategyTemplateId,
} from "./cacheStrategyTemplates";

const { t } = useI18n();
const appStore = useAppStore();

const items = ref<Array<CacheStrategy & { bound_group_count: number }>>([]);
const editing = ref<CacheStrategy | null>(null);
const deleting = ref<CacheStrategy | null>(null);
const groups = ref<AdminGroup[]>([]);
const selectedGroupIds = ref<number[]>([]);
const searchQuery = ref("");
const loading = ref(false);
const saving = ref(false);
const error = ref("");
const showDeleteConfirm = ref(false);
const selectedTemplateId = ref<CacheStrategyTemplateId>("blank");
const configDrafts = createCacheStrategyDrafts();
const lastSelectedProtocol = ref<"anthropic" | "gemini">("anthropic");
const bindingsReady = ref(false);
const bindingLoadVersion = ref(0);
const lastSelectedKind = ref<CacheStrategyConfig["kind"]>("prefix");

const filters = reactive({
  protocol: "",
  kind: "",
  status: "",
});

const platformOptions = computed(() => filterCacheStrategyPlatforms(CONCRETE_PLATFORM_OPTIONS));
const platformFilterOptions = computed(() => [{ value: "", label: t("admin.cacheStrategies.protocols.all") }, ...platformOptions.value]);
function handleProtocolChange(value: string | number | boolean | null) {
  if (!editing.value || (value !== "anthropic" && value !== "gemini")) return;
  editing.value.config = configDrafts.switch(editing.value.config, lastSelectedProtocol.value, lastSelectedKind.value, value, lastSelectedKind.value);
  lastSelectedProtocol.value = value;
  selectedTemplateId.value = "blank";
}

const kindOptions = computed(() => [
  {value:"usage_multiplier", label:t("admin.cacheStrategies.multiplier.title")},
  ...(["stable_segment_cache", "prefix_tool_plus", "bounded_high_cache"] as const).map((value) => ({value, label: t(`admin.cacheStrategies.advanced.${value}`)})),
  {
    value: "prefix",
    label: t("admin.cacheStrategies.kinds.prefix"),
  },
  {
    value: "tool_aware",
    label: t("admin.cacheStrategies.kinds.toolAware"),
  },
  {
    value: "disabled",
    label: t("admin.cacheStrategies.kinds.disabled"),
  },
]);

const kindFilterOptions = computed(() => [
  {
    value: "",
    label: t("admin.cacheStrategies.allKinds"),
  },
  ...kindOptions.value,
]);

const statusFilterOptions = computed(() => [
  {
    value: "",
    label: t("admin.cacheStrategies.allStatuses"),
  },
  {
    value: "enabled",
    label: t("admin.cacheStrategies.enabled"),
  },
  {
    value: "disabled",
    label: t("admin.cacheStrategies.disabled"),
  },
]);

const ratioModeOptions = computed(() => [
  {
    value: "uniform",
    label: t("admin.cacheStrategies.ratioModes.uniform"),
  },
  {
    value: "independent",
    label: t("admin.cacheStrategies.ratioModes.independent"),
  },
]);

const breakpointOptions = computed(() => [
  {
    value: "client_only",
    label: t("admin.cacheStrategies.breakpointModes.clientOnly"),
  },
  {
    value: "hybrid",
    label: t("admin.cacheStrategies.breakpointModes.hybrid"),
  },
  {
    value: "auto",
    label: t("admin.cacheStrategies.breakpointModes.auto"),
  },
]);

// 空串 = 不强制，必须是第一项（默认值），与后端 CacheTTLTierUnset 对齐。
const zeroUsageSides = ['input', 'output'] as const;
const reportedTtlModes = ['', 'follow_request_default_5m', 'follow_request_default_1h', 'force_5m', 'force_1h', 'upstream_then_request_default_5m'] as const;
const reportedTtlModeOptions = computed(() => reportedTtlModes.map(value => ({ value, label: t(`admin.cacheStrategies.compatibility.ttlModes.${value || 'legacy'}`) })));
const zeroUsageFallbackOptions = computed(() => ['keep', 'range', 'ratio'].map(value => ({ value, label: t(`admin.cacheStrategies.compatibility.fallbacks.${value}`) })));
function setReportedTtlMode(value: string | number | boolean | null) {
  if (!editing.value || !reportedTtlModes.includes(value as typeof reportedTtlModes[number])) return;
  editing.value.config.reported_ttl_mode = value as CacheStrategyConfig['reported_ttl_mode'];
  if (value) editing.value.config.forced_ttl_tier = '';
}
function initializeZeroUsageRepair() {
  if (!editing.value) return;
  const side = { enabled: true, fallback: 'keep' as const, min_tokens: 1, max_tokens: 20, ratio_percent: 0.5 };
  editing.value.config.zero_usage_repair = { input: { ...side }, output: { ...side } };
}

const forcedTtlTierOptions = computed(() => [
  {
    value: "",
    label: t("admin.cacheStrategies.form.forcedTtlTierFollow"),
  },
  {
    value: "5m",
    label: t("admin.cacheStrategies.form.forcedTtlTier5m"),
  },
  {
    value: "1h",
    label: t("admin.cacheStrategies.form.forcedTtlTier1h"),
  },
]);

// 默认项排在最前：分组 + 会话。
const scopeModeOptions = computed(() => [
  {
    value: "group_session",
    label: t("admin.cacheStrategies.scopeModes.groupSession"),
  },
  {
    value: "group_account_session",
    label: t("admin.cacheStrategies.scopeModes.groupAccountSession"),
  },
]);

const dynamicContentModeOptions = computed(() => [
  {
    value: "exclude",
    label: t("admin.cacheStrategies.dynamicContentModes.exclude"),
  },
  {
    value: "allow",
    label: t("admin.cacheStrategies.dynamicContentModes.allow"),
  },
]);

const usageModeOptions = computed(() => [
  {
    value: "raw",
    label: t("admin.cacheStrategies.usageModes.raw"),
  },
  {
    value: "preserve",
    label: t("admin.cacheStrategies.usageModes.preserve"),
  },
  {
    value: "sample_max",
    label: t("admin.cacheStrategies.usageModes.sampleMax"),
  },
  {
    value: "sample_target",
    label: t("admin.cacheStrategies.usageModes.sampleTarget"),
  },
]);

const columns = computed<Column[]>(() => [
  {
    key: "name",
    label: t("admin.cacheStrategies.name"),
    sortable: true,
  },
  { key: "protocol", label: t("admin.cacheStrategies.protocols.label") },
  {
    key: "kind",
    label: t("admin.cacheStrategies.kind"),
    sortable: true,
  },
  {
    key: "usage_summary",
    label: t("admin.cacheStrategies.usageSummary"),
  },
  {
    key: "enabled",
    label: t("admin.cacheStrategies.status"),
    sortable: true,
  },
  {
    key: "bound_group_count",
    label: t("admin.cacheStrategies.boundGroups"),
    sortable: true,
  },
  {
    key: "revision",
    label: t("admin.cacheStrategies.revision"),
    sortable: true,
  },
  {
    key: "actions",
    label: t("admin.cacheStrategies.actions"),
  },
]);

const filteredItems = computed(() => {
  return items.value.filter((item) => {
    const matchesKind = !filters.kind || item.config.kind === filters.kind;
    const matchesStatus =
      !filters.status ||
      (filters.status === "enabled" && item.enabled) ||
      (filters.status === "disabled" && !item.enabled);
    return matchesKind && matchesStatus && (!filters.protocol || cacheStrategyProtocol(item.config) === filters.protocol);
  });
});

const editingStrategyId = computed(() => editing.value?.id ?? 0);
const compatibleGroups = computed(() => groups.value.filter(
  group => editing.value && group.platform === cacheStrategyProtocol(editing.value.config),
));

watch(compatibleGroups, (available) => {
  const allowed = new Set(available.map(group => group.id));
  selectedGroupIds.value = selectedGroupIds.value.filter(id => allowed.has(id));
});

const disabledGroupIds = computed(() =>
  groups.value
    .filter((group) => {
      const strategyId = group.cache_strategy_id ?? null;
      return strategyId !== null && strategyId !== editingStrategyId.value;
    })
    .map((group) => group.id),
);

async function loadGroups() {
  try {
    groups.value = await groupsAPI.getAllIncludingInactive();
  } catch {
    groups.value = [];
  }
}

function defaults(kind: CacheStrategyConfig["kind"] = "prefix", protocol: NonNullable<CacheStrategyConfig["protocol"]> = "anthropic") {
  return createDefaultCacheStrategyConfig(kind, protocol);
}

const templateOptions = computed(() => [
  {
    value: "blank",
    label: t("admin.cacheStrategies.templates.blank.name"),
    description: t("admin.cacheStrategies.templates.blank.description"),
  },
  ...(editing.value?.config.protocol === "gemini" ? geminiCacheKinds.map(kind => ({
    value: kind === "tool_aware" ? "kiro_rs_tool" : kind === "prefix" ? "high_cache" : kind,
    label: `Gemini · ${kindLabel(kind)}`,
    description: t(`admin.cacheStrategies.protocols.${kind}Hint`),
  })) : cacheStrategyTemplates.map((template) => ({
    value: template.id,
    label: t(template.nameKey),
    description: t(template.descriptionKey),
  }))),
]);

const selectedTemplateDescription = computed(() => {
  const template = cacheStrategyTemplates.find(
    (candidate) => candidate.id === selectedTemplateId.value,
  );
  if (editing.value?.config.protocol === "gemini") return t(`admin.cacheStrategies.protocols.${editing.value.config.kind}Hint`);
  return template ? t(template.descriptionKey) : "";
});

function kindDescription(kind: CacheStrategyConfig["kind"]) {
  if (kind === "usage_multiplier") return t("admin.cacheStrategies.multiplier.hint");
  if (editing.value?.config.protocol === "gemini" && kind !== "disabled") return t(`admin.cacheStrategies.protocols.${kind}Hint`);
  if (["stable_segment_cache", "prefix_tool_plus", "bounded_high_cache"].includes(kind)) return t(`admin.cacheStrategies.advanced.${kind}Hint`);
  if (kind === "tool_aware") {
    return t("admin.cacheStrategies.kindDescriptions.toolAware");
  }
  if (kind === "disabled") {
    return t("admin.cacheStrategies.kindDescriptions.disabled");
  }
  return t("admin.cacheStrategies.kindDescriptions.prefix");
}

function kindLabel(kind: CacheStrategyConfig["kind"]) {
  if (kind === "usage_multiplier") return t("admin.cacheStrategies.multiplier.title");
  if (["stable_segment_cache", "prefix_tool_plus", "bounded_high_cache"].includes(kind)) return t(`admin.cacheStrategies.advanced.${kind}`);
  if (kind === "tool_aware") {
    return t("admin.cacheStrategies.kinds.toolAware");
  }
  if (kind === "disabled") {
    return t("admin.cacheStrategies.kinds.disabled");
  }
  return t("admin.cacheStrategies.kinds.prefix");
}

function multiplierSummary(config: CacheStrategyConfig) {
  const fields = config.protocol === "gemini" ? ["input", "output", "cache_read"] as const : ["input", "output", "cache_read", "cache_creation"] as const;
  return fields.map(field => `${t(`admin.cacheStrategies.multiplier.${field}`)} > ${config.usage_multiplier?.[field].threshold_tokens ?? 0}: ×${config.usage_multiplier?.[field].multiplier ?? 1}`).join(" · ");
}

function usageModeLabel(mode?: string) {
  switch (mode) {
    case "preserve":
      return t("admin.cacheStrategies.usageModes.preserveShort");
    case "sample_max":
      return t("admin.cacheStrategies.usageModes.sampleMaxShort");
    case "sample_target":
      return t("admin.cacheStrategies.usageModes.sampleTargetShort");
    case "raw":
    default:
      return t("admin.cacheStrategies.usageModes.rawShort");
  }
}

function validateFinalCapJitter(config: CacheStrategyConfig): string | null {
  if (config.kind === "usage_multiplier") return null;
  const groups = [
    [
      config.usage.final_output_max_tokens,
      config.usage.final_output_jitter_min_tokens,
      config.usage.final_output_jitter_max_tokens,
    ],
    [
      config.usage.final_cache_read_max_tokens,
      config.usage.final_cache_read_jitter_min_tokens,
      config.usage.final_cache_read_jitter_max_tokens,
    ],
    [
      config.usage.final_cache_creation_max_tokens,
      config.usage.final_cache_creation_jitter_min_tokens,
      config.usage.final_cache_creation_jitter_max_tokens,
    ],
  ];

  for (const [cap, min, max] of groups) {
    if (cap <= 0 || max <= 0) {
      continue;
    }
    if (cap <= 1 || min < 0 || max < 0 || min >= max || min >= cap) {
      return t("admin.cacheStrategies.form.finalCapJitterValidationError");
    }
  }
  return null;
}

function openCreate() {
  if (saving.value) return;
  configDrafts.clear();
  bindingLoadVersion.value++;
  bindingsReady.value = true;
  lastSelectedProtocol.value = "anthropic";
  error.value = "";
  selectedGroupIds.value = [];
  selectedTemplateId.value = "blank";
  lastSelectedKind.value = "prefix";
  editing.value = {
    id: 0,
    name: "",
    description: "",
    enabled: true,
    revision: 0,
    config: defaults(),
    created_at: "",
    updated_at: "",
  };
}

// 搜索框此前只把输入写进 searchQuery，没有任何地方监听它，
// 所以输入名称/描述不会触发请求 —— 只有刷新等动作顺带带上关键字才生效。
// 后端 List 已经按 name/description 做大小写不敏感匹配，这里补上防抖触发即可。
const debouncedSearch = useDebounceFn(() => {
  void load();
}, 300);

watch(searchQuery, () => {
  debouncedSearch();
});

async function load() {
  loading.value = true;
  error.value = "";

  try {
    items.value = await api.list(searchQuery.value.trim());
  } catch (e: any) {
    error.value = extractI18nErrorMessage(
      e,
      t,
      "admin.cacheStrategies",
      t("admin.cacheStrategies.loadFailed"),
    );
  } finally {
    loading.value = false;
  }
}

async function edit(item: CacheStrategy) {
  if (saving.value) return;
  configDrafts.clear();
  bindingsReady.value = false;
  selectedGroupIds.value = [];
  error.value = "";
  const loadVersion = ++bindingLoadVersion.value;
  selectedTemplateId.value = "blank";
  const cloned = JSON.parse(JSON.stringify(item)) as CacheStrategy;
  cloned.config = completeCacheStrategyConfig(cloned.config);
  editing.value = cloned;
  lastSelectedKind.value = cloned.config.kind;
  lastSelectedProtocol.value = cacheStrategyProtocol(cloned.config);
  try {
    const bound = await api.groups(item.id);
    if (bindingLoadVersion.value !== loadVersion) return;
    selectedGroupIds.value = bound
      .filter(group => editing.value && group.platform === cacheStrategyProtocol(editing.value.config))
      .map(group => group.id);
    bindingsReady.value = true;
  } catch (e: any) {
    if (bindingLoadVersion.value !== loadVersion) return;
    error.value = t("admin.cacheStrategies.audit.bindingsLoadFailed");
    appStore.showError(error.value);
  }
}

function closeEditor() {
  if (saving.value) return;
  bindingLoadVersion.value++;
  bindingsReady.value = false;
  configDrafts.clear();
  editing.value = null;
  selectedGroupIds.value = [];
  selectedTemplateId.value = "blank";
  lastSelectedKind.value = "prefix";
}

function applyTemplate(value: string | number | boolean | null) {
  if (!editing.value || editing.value.id) {
    return;
  }

  if (typeof value !== "string" && typeof value !== "number") {
    return;
  }
  configDrafts.clear();
  const templateId = String(value) as CacheStrategyTemplateId;
  selectedTemplateId.value = templateId;
  if (templateId === "blank") {
    editing.value.config = defaults("prefix", cacheStrategyProtocol(editing.value.config));
    editing.value.name = "";
    editing.value.description = "";
    lastSelectedKind.value = "prefix";
    return;
  }

  const template = cacheStrategyTemplates.find(
    (candidate) => candidate.id === templateId,
  );
  if (!template) {
    return;
  }

  const protocol = cacheStrategyProtocol(editing.value.config);
  editing.value.config = configureCacheProtocol(protocol === "gemini" ? defaults(template.createConfig().kind, protocol) : template.createConfig(), protocol);
  editing.value.name = editing.value.config.protocol === "gemini" ? `Gemini · ${kindLabel(editing.value.config.kind)}` : t(template.nameKey);
  editing.value.description = editing.value.config.protocol === "gemini" ? kindDescription(editing.value.config.kind) : t(template.descriptionKey);
  lastSelectedKind.value = editing.value.config.kind;
}

function handleKindChange(value: string | number | boolean | null) {
  if (!editing.value) {
    return;
  }

  if (typeof value !== "string" && typeof value !== "number") {
    return;
  }
  const nextKind = String(value) as CacheStrategyConfig["kind"];
  editing.value.config = configDrafts.switch(editing.value.config, lastSelectedProtocol.value, lastSelectedKind.value, lastSelectedProtocol.value, nextKind);
  selectedTemplateId.value = "blank";
  lastSelectedKind.value = nextKind;
}

async function save() {
  if (!editing.value || saving.value || !bindingsReady.value) {
    return;
  }

  error.value = "";
  const validationError = validateFinalCapJitter(editing.value.config);
  if (validationError) {
    error.value = validationError;
    appStore.showError(validationError);
    return;
  }

  saving.value = true;
  let strategySaved = false;

  try {
    const item = editing.value;
    const allowedGroupIds = new Set(compatibleGroups.value.map(group => group.id));
    const desiredGroupIds = selectedGroupIds.value.filter(id => allowedGroupIds.has(id));
    const payload = {
      name: item.name,
      description: item.description,
      enabled: item.enabled,
      config: item.config,
    };

    let saved: CacheStrategy;
    if (item.id) {
      saved = await api.update(item.id, {
        ...payload,
        expected_revision: item.revision,
      });
    } else {
      saved = await api.create(payload);
    }

    // Persist the new identity/revision before the separately transactional binding request.
    editing.value = saved;
    strategySaved = true;
    if (saved.id) await api.replaceGroups(saved.id, desiredGroupIds);

    saving.value = false;
    closeEditor();
    appStore.showSuccess(t("admin.cacheStrategies.saveSuccess"));
    await Promise.all([load(), loadGroups()]);
  } catch (e: any) {
    const message = extractI18nErrorMessage(
      e,
      t,
      "admin.cacheStrategies",
      t("admin.cacheStrategies.saveFailed"),
    );
    error.value = strategySaved ? `${t("admin.cacheStrategies.audit.partialSave")} ${message}` : message;
    appStore.showError(error.value);
  } finally {
    saving.value = false;
  }
}

async function duplicate(item: CacheStrategy) {
  try {
    await api.duplicate(
      item.id,
      t("admin.cacheStrategies.copyName", { name: item.name }),
    );
    appStore.showSuccess(t("admin.cacheStrategies.copySuccess"));
    await load();
  } catch (e: any) {
    const message = extractI18nErrorMessage(
      e,
      t,
      "admin.cacheStrategies",
      t("admin.cacheStrategies.duplicateFailed"),
    );
    error.value = message;
    appStore.showError(message);
  }
}

async function toggle(item: CacheStrategy) {
  try {
    await api.setEnabled(item.id, !item.enabled);
    appStore.showSuccess(t("admin.cacheStrategies.toggleSuccess"));
    await load();
  } catch (e: any) {
    const message = extractI18nErrorMessage(
      e,
      t,
      "admin.cacheStrategies",
      t("admin.cacheStrategies.toggleFailed"),
    );
    error.value = message;
    appStore.showError(message);
  }
}

function requestRemove(item: CacheStrategy) {
  deleting.value = item;
  showDeleteConfirm.value = true;
}

async function confirmRemove() {
  if (!deleting.value) {
    return;
  }

  try {
    await api.remove(deleting.value.id);
    showDeleteConfirm.value = false;
    deleting.value = null;
    appStore.showSuccess(t("admin.cacheStrategies.deleteSuccess"));
    await load();
  } catch (e: any) {
    const message = extractI18nErrorMessage(
      e,
      t,
      "admin.cacheStrategies",
      t("admin.cacheStrategies.deleteFailed"),
    );
    error.value = message;
    appStore.showError(message);
  }
}

onMounted(async () => {
  await Promise.all([load(), loadGroups()]);
});
</script>
