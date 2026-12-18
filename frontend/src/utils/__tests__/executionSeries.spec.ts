// Copyright 2026 Benjamin Touchard (Kolapsis)
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest'
import { groupExecutions } from '../executionSeries'
import type { HeartbeatExecution } from '@/services/heartbeatApi'

const exec = (id: string, outcome: HeartbeatExecution['outcome']): HeartbeatExecution => ({ id, heartbeat_id: 'hb', outcome })

describe('groupExecutions', () => {
  it('merges consecutive successes and leaves the other outcomes alone', () => {
    const groups = groupExecutions([
      exec('7', 'success'), exec('6', 'success'),
      exec('5', 'failure'), exec('4', 'failure'),
      exec('3', 'success'),
      exec('2', 'timeout'),
      exec('1', 'success'),
    ])
    expect(groups.map(g => g.map(e => e.id))).toEqual([['7', '6'], ['5'], ['4'], ['3'], ['2'], ['1']])
  })

  it('returns nothing for no execution', () => {
    expect(groupExecutions([])).toEqual([])
  })
})
