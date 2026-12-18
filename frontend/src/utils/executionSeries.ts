// Copyright 2026 Benjamin Touchard (Kolapsis)
// SPDX-License-Identifier: Apache-2.0

import type { HeartbeatExecution } from '@/services/heartbeatApi'

/** Groups consecutive successes into one series; every other execution stays alone. */
export function groupExecutions(executions: HeartbeatExecution[]): HeartbeatExecution[][] {
  const series: HeartbeatExecution[][] = []
  for (const exec of executions) {
    const last = series[series.length - 1]
    if (exec.outcome === 'success' && last?.[0]?.outcome === 'success') last.push(exec)
    else series.push([exec])
  }
  return series
}
