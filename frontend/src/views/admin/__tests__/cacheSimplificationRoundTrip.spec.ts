import { describe, expect, it } from 'vitest'
import { readFileSync, writeFileSync } from 'node:fs'
import { resolve } from 'node:path'
import type { CacheStrategyConfig } from '@/api/admin/cacheStrategies'
import { completeCacheStrategyConfig, createCacheStrategyDrafts } from '../cacheStrategyEditor'
import defaults from '../cacheStrategyDefaults.json'

const fixturePath = resolve(process.cwd(), '../backend/internal/service/testdata/cache_simplification_configs.json')
const migrated = JSON.parse(readFileSync(fixturePath, 'utf8')) as Array<{id: string; config: CacheStrategyConfig}>
const entries = [...migrated, ...Object.entries(defaults).map(([id, config]) => ({id: `default-${id}`, config: config as CacheStrategyConfig}))]

describe('all imported and default configurations retain independent controls', () => {
  it.each(entries)('$id editor completion and mode switching are lossless', ({config}) => {
    const original = structuredClone(config)
    const completed = completeCacheStrategyConfig(config)
    expect(completed).toMatchObject(config)
    const drafts = createCacheStrategyDrafts()
    const protocol = config.protocol ?? 'anthropic'
    const alternative = config.kind === 'prefix' ? 'prefix_tool_plus' : 'prefix'
    const other = drafts.switch(completed, protocol, config.kind, protocol, alternative)
    const returned = drafts.switch(other, protocol, alternative, protocol, config.kind)
    expect(returned).toEqual(completed)
    expect(config).toEqual(original)
  })

  it('exports the actual editor serialization for backend differential verification', () => {
    const destination = process.env.CACHE_SIMPLIFICATION_ROUNDTRIP
    const roundtrips = entries.map(({id, config}) => ({id, config: completeCacheStrategyConfig(config)}))
    expect(roundtrips).toHaveLength(49)
    if (destination) writeFileSync(destination, JSON.stringify(roundtrips, null, 2) + '\n')
  })
})
